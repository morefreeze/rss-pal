#!/usr/bin/env python3
"""Patch the frontend bind source without replacing it with stock nginx.conf.

Only a recognized flat API proxy can supply new exact image and PWA locations.
Other configuration is preserved. stdout is empty for no change, or the backup pathname
after an atomic replacement (which requires frontend container recreation).
"""
import dataclasses
import datetime
import os
import pathlib
import re
import stat
import sys
import tempfile


class Refused(ValueError):
    pass


@dataclasses.dataclass
class Node:
    words: list
    start: int
    end: int
    opening: int = -1
    children: list = dataclasses.field(default_factory=list)


# Preserve token offsets, quoted values, escaped characters, and comments.
# Unsupported or malformed syntax is rejected rather than partially rewritten.
TOKEN = re.compile(r'''\s+|\#[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[{};]|(?:\\.|[^\s{};\#"'])+''')


def parse(source):
    tokens = []
    position = 0
    for match in TOKEN.finditer(source):
        if match.start() != position:
            raise Refused("unrecognized nginx syntax")
        position = match.end()
        token = match.group()
        if not token.isspace() and not token.startswith("#"):
            tokens.append((token, match.start(), match.end()))
    if position != len(source):
        raise Refused("unrecognized nginx syntax")
    cursor = 0

    def block(nested=False):
        nonlocal cursor
        nodes, words, start = [], [], 0
        while cursor < len(tokens):
            token, begin, end = tokens[cursor]
            cursor += 1
            if token == "}":
                if words or not nested:
                    raise Refused("unbalanced nginx block")
                return nodes, end
            if token in ("{", ";"):
                if not words:
                    raise Refused("empty nginx directive")
                # Classifiers require plain keywords. Check every node before
                # descending or dispatching, so quoted server/location/include
                # names cannot hide routes. Quoted arguments remain untouched.
                if any(character in words[0] for character in ("'", '"', "\\")):
                    raise Refused("quoted or escaped directive names require review")
                node = Node(words, start, end)
                if token == "{":
                    node.opening = begin
                    node.children, node.end = block(True)
                nodes.append(node)
                words = []
            else:
                if not words:
                    start = begin
                words.append(token)
        if nested or words:
            raise Refused("unterminated nginx directive")
        return nodes, len(source)

    return block()[0]


ALLOWED = {"set", "proxy_pass", "proxy_http_version", "proxy_set_header", "proxy_cache_bypass",
           "proxy_read_timeout", "proxy_connect_timeout", "proxy_send_timeout"}
FEEDBACK_ALLOWED = ALLOWED | {"client_max_body_size"}


def _proxy_contract(node, allowed, *, require_timeout=True):
    if any(child.opening >= 0 or child.words[0] not in allowed for child in node.children):
        raise Refused("unrecognized API proxy directives")
    directives = {}
    for child in node.children:
        directives.setdefault(child.words[0], []).append(child)
    passes = directives.get("proxy_pass", [])
    if len(passes) != 1 or len(passes[0].words) != 2:
        raise Refused("API proxy needs one explicit upstream")
    upstream = passes[0].words[1]
    settings = directives.get("set", [])
    if upstream.startswith("$"):
        if len(settings) != 1 or len(settings[0].words) != 3 or settings[0].words[1] != upstream:
            raise Refused("API upstream variable is not defined locally")
        upstream = settings[0].words[2]
    elif settings:
        raise Refused("unrecognized API variable settings")
    # A URI suffix, even '/', changes proxy_pass's prefix replacement when
    # copied into an exact location. Accept origin-only upstreams, never infer
    # how a private path-rewriting proxy should be transformed.
    if not re.fullmatch(r"https?://[A-Za-z0-9_.:\[\]-]+(?::[0-9]+)?", upstream):
        raise Refused("API upstream must be an origin without URI components")
    headers = {}
    for header in directives.get("proxy_set_header", []):
        if len(header.words) != 3 or header.words[1].lower() in headers:
            raise Refused("ambiguous API headers")
        headers[header.words[1].lower()] = header.words[2]
    if not {"host", "x-real-ip", "x-forwarded-for"}.issubset(headers):
        raise Refused("API identity headers are incomplete")
    for name in allowed - {"set", "proxy_pass", "proxy_set_header"}:
        if len(directives.get(name, [])) > 1:
            raise Refused("duplicate API proxy directive")
    timeouts = directives.get("proxy_read_timeout", [])
    timeout = None
    if timeouts:
        if len(timeouts[0].words) != 2 or not re.fullmatch(r"\d+[smh]?", timeouts[0].words[1]):
            raise Refused("API read timeout is not explicit")
        timeout = timeouts[0]
    elif require_timeout:
        raise Refused("API read timeout is not explicit")
    body_sizes = directives.get("client_max_body_size", [])
    body_size = None
    if body_sizes:
        if len(body_sizes[0].words) != 2 or not re.fullmatch(r"\d+[kKmMgG]?", body_sizes[0].words[1]):
            raise Refused("invalid client_max_body_size directive")
        body_size = body_sizes[0]
    return upstream, headers, timeout, body_size


def proxy_contract(node):
    upstream, headers, timeout, _ = _proxy_contract(node, ALLOWED, require_timeout=True)
    return upstream, headers, timeout


def feedback_proxy_contract(node):
    return _proxy_contract(node, FEEDBACK_ALLOWED, require_timeout=False)


IMAGE_PATH = "/api/proxy/image"
FEEDBACK_PATHS = ("/api/feedback", "/api/public/feedback")
SUMMARY_PATTERN = '"^/api/articles/[0-9]+/summary$"'
SUMMARY_DIRECTIVES = [
    ["proxy_buffering", "off"], ["proxy_cache", "off"], ["gzip", "off"],
    ["proxy_pass_header", "X-Accel-Buffering"],
]
FEEDBACK_BODY_SIZE = "18m"
FEEDBACK_READ_TIMEOUT = "60s"
MANAGED_API_PATHS = (IMAGE_PATH, *FEEDBACK_PATHS)


def location_token(token):
    if token[0] in ("'", '"'):
        # nginx and Python do not share string/regex escape semantics. Simple
        # quoted tokens are unambiguous; escaped quoted tokens need review.
        if token[-1] != token[0] or "\\" in token[1:-1]:
            raise Refused("unsupported escaped location token")
        return token[1:-1]
    return token


def regex_matches_any_path(pattern, insensitive, target_paths):
    # Prove disjointness from a mandatory literal prefix without interpreting
    # the suffix's character classes as Python regexes. Reject ALL alternation
    # (even nested), escapes and PCRE extensions in this shortcut: they could
    # hide an unanchored branch or change the meaning of the literal prefix.
    if pattern.isascii() and not any(marker in pattern for marker in ("|", "\\", "(?", "(*")):
        literal = re.match(r"\^(/[A-Za-z0-9_/-]+)", pattern)
        if literal:
            prefix = literal[1]
            # A following quantifier can make the final literal optional.
            if pattern[literal.end():literal.end() + 1] in ("?", "*", "{"):
                prefix = prefix[:-1]
            check_prefix = prefix.lower() if insensitive else prefix
            if check_prefix and all(not path.startswith(check_prefix) for path in target_paths):
                return False
    # Only a small ASCII regex subset has equivalent nginx PCRE/Python
    # semantics here. Inline flags, lookarounds, verbs, character classes,
    # backreferences and PCRE escapes are unknown, even if Python accepts them.
    # Retain the established unquoted static-extension regex and simple
    # unrelated path regexes; refuse everything we cannot prove disjoint.
    if not pattern.isascii() or any(marker in pattern for marker in ("(?", "(*", "[", "]")):
        raise Refused("unsupported regex location could match managed API endpoint")
    cursor = 0
    while cursor < len(pattern):
        if pattern[cursor] == "\\":
            cursor += 1
            if cursor == len(pattern) or pattern[cursor] not in ".-+*?^$(){}|/":
                raise Refused("unsupported PCRE escape could match managed API endpoint")
        cursor += 1
    try:
        flags = re.ASCII | (re.IGNORECASE if insensitive else 0)
        return any(re.search(pattern, path, flags) is not None for path in target_paths)
    except re.error as error:
        raise Refused("unsupported regex location could match managed API endpoint") from error


def check_managed_location_conflicts(server, api, managed):
    api_path = api.words[-1]
    for node in server.children:
        if node.words[0] == "include":
            raise Refused("included server routes could conflict with managed API endpoints")
        if node.words[0] != "location" or node is api or node in managed:
            continue
        words = [location_token(token) for token in node.words]
        if len(words) == 3 and words[1] in ("~", "~*"):
            if regex_matches_any_path(words[2], words[1] == "~*", MANAGED_API_PATHS):
                raise Refused("regex location conflicts with managed API endpoint")
            continue
        if len(words) == 2:
            modifier, path = "", words[1]
            if path.startswith("@"):
                continue  # Named locations are not selected by request URI.
        elif len(words) == 3 and words[1] in ("=", "^~"):
            modifier, path = words[1:]
        else:
            raise Refused("unrecognized location could match managed API endpoint")
        if not path.startswith("/") or "\\" in path:
            raise Refused("unrecognized location URI")
        if modifier == "=":
            conflict = path in MANAGED_API_PATHS
        else:
            conflict = any(target.startswith(path) and len(path) > len(api_path) for target in MANAGED_API_PATHS)
        if conflict:
            raise Refused("more-specific location conflicts with managed API endpoint")


def missing_pwa_locations(server, indent):
    static = [
        ["try_files", "$uri", "=404"],
        ["add_header", "Cache-Control", '"no-cache, must-revalidate"'],
    ]
    locations = [
        ("/push-worker.js", static),
        ("/manifest.webmanifest", [["default_type", "application/manifest+json"], *static]),
    ]
    blocks = []
    for path, directives in locations:
        exact = [
            node for node in server.children
            if len(node.words) == 3 and node.words[0] == "location"
            and location_token(node.words[1]) == "=" and location_token(node.words[2]) == path
        ]
        if exact:
            if len(exact) != 1 or [child.words for child in exact[0].children] != directives:
                raise Refused(f"existing {path} location has unexpected directives")
            continue
        blocks.append(
            f"{indent}location = {path} {{\n"
            + "".join(f"{indent}    {' '.join(words)};\n" for words in directives)
            + f"{indent}}}\n\n"
        )
    return "".join(blocks)


def exact_locations(server, path):
    return [
        node for node in server.children
        if len(node.words) == 3 and node.words[0] == "location"
        and location_token(node.words[1]) == "=" and location_token(node.words[2]) == path
    ]


def flat_proxy_body(source, api):
    if all(child.opening < 0 for child in api.children):
        return source[api.opening:api.end]
    nested = next(child for child in api.children if child.words == ["location", "~", SUMMARY_PATTERN])
    # The summary block is inserted before all flat directives. Preserve
    # offsets so the existing body edits still address the right directives.
    return source[api.opening:nested.start] + " " * (nested.end - nested.start) + source[nested.end:api.end]


def build_feedback_body(source, api, timeout):
    body = flat_proxy_body(source, api)
    start, end = timeout.start - api.opening, timeout.end - api.opening
    body = body[:start] + f"proxy_read_timeout {FEEDBACK_READ_TIMEOUT};" + body[end:]
    first = api.children[0]
    child_line = source.rfind("\n", api.opening, first.start)
    if child_line >= 0 and source[child_line + 1:first.start].strip() == "":
        child_indent = source[child_line + 1:first.start]
        ins_pos = child_line + 1 - api.opening
        return body[:ins_pos] + f"{child_indent}client_max_body_size {FEEDBACK_BODY_SIZE};\n" + body[ins_pos:]
    ins_pos = first.start - api.opening
    return body[:ins_pos] + f"client_max_body_size {FEEDBACK_BODY_SIZE}; " + body[ins_pos:]


def directive_indent(source, block_node, child):
    line_start = source.rfind("\n", block_node.opening, child.start)
    if line_start >= 0 and source[line_start + 1:child.start].strip() == "":
        return line_start + 1, source[line_start + 1:child.start]
    return -1, ""


def ensure_summary_location(source, parent, proxy, indent, edits):
    # When this is the inner hop, point to the same existing upstream and copy
    # the full header set; a nested proxy_pass is not reliably inherited.
    words = ["location", "~", SUMMARY_PATTERN]
    expected = [child.words for child in proxy.children if child.opening < 0 and child.words[0] in ALLOWED]
    expected = [tokens for tokens in expected if tokens[0] not in ("proxy_http_version", "proxy_read_timeout", "proxy_cache_bypass")
                and not (tokens[0] == "proxy_set_header" and tokens[1].lower() in ("upgrade", "connection", "accept-encoding"))]
    expected += [["proxy_http_version", "1.1"], ["proxy_set_header", "Connection", '\"\"'],
                 ["proxy_set_header", "Accept-Encoding", '\"\"'], ["proxy_read_timeout", "60s"], *SUMMARY_DIRECTIVES]
    matches = [child for child in parent.children if child.words == words]
    if matches:
        if len(matches) != 1 or any(child.opening >= 0 for child in matches[0].children) or sorted(child.words for child in matches[0].children) != sorted(expected):
            raise Refused("unexpected summary stream location")
        return
    # First regex wins; preserve exact and unrelated API matches.
    block = "\n" + indent + " ".join(words) + " {\n"
    block += "".join(f"{indent}    {' '.join(tokens)};\n" for tokens in expected)
    block += indent + "}\n"
    if parent.opening == proxy.opening:
        edits.append((proxy.opening + 1, proxy.opening + 1, block))
    else:
        line = source.rfind("\n", 0, proxy.start) + 1
        edits.append((line, line, block))


def patched(source):
    servers = []

    def visit(nodes):
        for node in nodes:
            if node.words == ["server"]:
                servers.append(node)
            else:
                visit(node.children)

    visit(parse(source))
    edits, found = [], 0
    for server in servers:
        api = [node for node in server.children if node.words in (["location", "^~", "/api"], ["location", "/api"], ["location", "^~", "/api/"], ["location", "/api/"])]
        if not api:
            continue
        if len(api) != 1:
            raise Refused("ambiguous generic API location")
        found += 1
        api = api[0]
        base = dataclasses.replace(api, children=[node for node in api.children if node.words != ["location", "~", SUMMARY_PATTERN]])
        upstream, headers, timeout = proxy_contract(base)
        ensure_summary_location(source, api, base, " " * 8, edits)
        identity = {key: value for key, value in headers.items() if key not in ("upgrade", "connection")}
        image = exact_locations(server, IMAGE_PATH)
        if len(image) > 1:
            raise Refused("duplicate exact image locations")
        feedback_nodes = {}
        managed = list(image)
        for path in FEEDBACK_PATHS:
            matches = exact_locations(server, path)
            if len(matches) > 1:
                raise Refused(f"duplicate exact {path} locations")
            if matches:
                feedback_nodes[path] = matches[0]
                managed.append(matches[0])
        check_managed_location_conflicts(server, api, managed)
        line = source.rfind("\n", 0, api.start) + 1
        indent = source[line:api.start]
        pwa = missing_pwa_locations(server, indent)
        insertions = [pwa] if pwa else []
        for path in FEEDBACK_PATHS:
            node = feedback_nodes.get(path)
            if node is not None:
                fb_upstream, fb_headers, fb_timeout, fb_body_size = feedback_proxy_contract(node)
                fb_identity = {key: value for key, value in fb_headers.items() if key not in ("upgrade", "connection")}
                if fb_upstream != upstream or fb_identity != identity:
                    raise Refused(f"existing {path} proxy has a different upstream or identity")
                if fb_body_size is not None:
                    if fb_body_size.words[1] != FEEDBACK_BODY_SIZE:
                        edits.append((fb_body_size.start, fb_body_size.end, f"client_max_body_size {FEEDBACK_BODY_SIZE};"))
                else:
                    first_line, child_indent = directive_indent(source, node, node.children[0])
                    if first_line >= 0:
                        edits.append((first_line, first_line, f"{child_indent}client_max_body_size {FEEDBACK_BODY_SIZE};\n"))
                    else:
                        edits.append((node.children[0].start, node.children[0].start, f"client_max_body_size {FEEDBACK_BODY_SIZE}; "))
                if fb_timeout is not None:
                    if fb_timeout.words[1] != FEEDBACK_READ_TIMEOUT:
                        edits.append((fb_timeout.start, fb_timeout.end, f"proxy_read_timeout {FEEDBACK_READ_TIMEOUT};"))
                else:
                    last = node.children[-1]
                    last_line, child_indent = directive_indent(source, node, last)
                    if last_line >= 0:
                        edits.append((last.end, last.end, f"\n{child_indent}proxy_read_timeout {FEEDBACK_READ_TIMEOUT};"))
                    else:
                        edits.append((last.end, last.end, f" proxy_read_timeout {FEEDBACK_READ_TIMEOUT};"))
            else:
                insertions.append(indent + f"location = {path} " + build_feedback_body(source, api, timeout) + "\n\n")
        if image:
            image_upstream, image_headers, image_timeout = proxy_contract(image[0])
            # Upgrade/Connection are websocket-only. All origin identity
            # headers must agree even if an existing image location omits them.
            if image_upstream != upstream or any(image_headers.get(key) != value for key, value in identity.items()):
                raise Refused("existing image proxy has a different upstream or identity")
            if image_timeout.words[1] != "120s":
                edits.append((image_timeout.start, image_timeout.end, "proxy_read_timeout 120s;"))
        else:
            body = flat_proxy_body(source, api)
            start, end = timeout.start - api.opening, timeout.end - api.opening
            body = body[:start] + "proxy_read_timeout 120s;" + body[end:]
            insertions.append(indent + "location = /api/proxy/image " + body + "\n\n")
        inserted = "".join(insertions)
        if inserted:
            if indent.strip():
                raise Refused("generic API block must start on its own line")
            edits.append((line, line, inserted))
    if not found:
        raise Refused("no recognized generic API proxy")
    for start, end, replacement in sorted(edits, reverse=True):
        source = source[:start] + replacement + source[end:]
    return source


def read_regular(path):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
        raise Refused("config must be a regular, non-linked file")
    return path.read_bytes(), info


def atomic_write(path, contents, info):
    descriptor, temporary = tempfile.mkstemp(prefix="." + path.name + ".", dir=path.parent)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            os.fchmod(stream.fileno(), stat.S_IMODE(info.st_mode))
            current = os.fstat(stream.fileno())
            if (current.st_uid, current.st_gid) != (info.st_uid, info.st_gid):
                os.fchown(stream.fileno(), info.st_uid, info.st_gid)
            stream.write(contents)
            stream.flush()
            os.fsync(stream.fileno())
        latest = path.lstat()
        if (latest.st_ino, latest.st_dev, latest.st_mtime_ns, latest.st_size) != (info.st_ino, info.st_dev, info.st_mtime_ns, info.st_size):
            raise Refused("config changed during preparation")
        os.replace(temporary, path)
        directory = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def main():
    if sys.argv[1:] == ["--edge-summary-stdin"]:
        source = sys.stdin.read()
        parents = [node for node in parse(source) if node.words == ["server"] and
                   any(child.words == ["server_name", "rss.morefreeze.top"] for child in node.children) and
                   any(child.words[:2] == ["listen", "443"] for child in node.children)]
        if len(parents) != 1:
            raise Refused("expected one primary TLS server in edge config")
        parent = parents[0]
        fallback = [child for child in parent.children if child.words == ["location", "/"]]
        if len(fallback) != 1:
            raise Refused("expected one primary site proxy")
        upstream, _, _ = proxy_contract(fallback[0])
        if upstream != "http://127.0.0.1:8082":
            raise Refused("unexpected Tencent frontend origin")
        edits = []
        ensure_summary_location(source, parent, fallback[0], " " * 4, edits)
        for start, end, replacement in edits:
            source = source[:start] + replacement + source[end:]
        sys.stdout.write(source)
        return
    if sys.argv[1:] == ["--check-stdin"]:
        source = sys.stdin.read()
        if patched(source) != source:
            raise Refused("running nginx lacks the required summary, image proxy, feedback, or PWA asset locations")
        return
    if len(sys.argv) == 4 and sys.argv[1] == "--restore":
        backup, path = map(pathlib.Path, sys.argv[2:])
        if backup.parent != path.parent or not backup.name.startswith(path.name + ".image-proxy-") or backup.suffix != ".bak":
            raise Refused("unrecognized config backup")
        contents, _ = read_regular(backup)
        _, info = read_regular(path)
        atomic_write(path, contents, info)
        return
    if len(sys.argv) != 2:
        raise Refused("usage: ensure_image_proxy_nginx.py config | --check-stdin | --restore backup config")
    path = pathlib.Path(sys.argv[1]).absolute()
    original, info = read_regular(path)
    updated = patched(original.decode("utf-8")).encode("utf-8")
    if updated == original:
        return
    # Verify the generated configuration is self-consistent before creating
    # either a backup or a replacement. nginx performs its own syntax check
    # after the frontend has remounted the new inode and before API startup.
    if patched(updated.decode("utf-8")).encode("utf-8") != updated:
        raise Refused("generated frontend locations are not stable")
    timestamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ")
    backup = path.with_name(path.name + ".image-proxy-" + timestamp + ".bak")
    with backup.open("xb") as stream:
        os.fchmod(stream.fileno(), stat.S_IMODE(info.st_mode))
        stream.write(original)
        stream.flush()
        os.fsync(stream.fileno())
    atomic_write(path, updated, info)
    print(backup)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError) as error:
        print("image proxy nginx preparation refused: " + str(error), file=sys.stderr)
        sys.exit(1)
