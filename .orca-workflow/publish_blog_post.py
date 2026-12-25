#!/usr/bin/env python3
"""Commit a manually approved, due article from the growth queue to Jekyll."""
from __future__ import annotations

import argparse
from datetime import datetime
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time
from urllib.parse import quote, unquote

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'growth-dashboard'))
from publish_queue import (CST, _sanitize_topics, blog_frequency, blog_is_due,
                           blog_wechat_markers, parse_blog_time, sanitize_blog_fields)

BLOG_REPO = Path('/Users/bytedance/mygit/morefreeze.github.io')
GH_REPO = 'morefreeze/morefreeze.github.io'
SITE = 'https://blog.morefreeze.top'
SAFE_REMOTE = re.compile(r'[a-zA-Z0-9][a-zA-Z0-9_.-]*')
SAFE_IMAGE = re.compile(r'[a-zA-Z0-9][a-zA-Z0-9_.-]*')
SAFE_ID = re.compile(r'[a-zA-Z0-9_-]{4,100}')
RECEIPT = re.compile(r'^RSS-Pal-Blog: ([a-zA-Z0-9_-]{4,100}) (\S+) (\d{4}-\d{2}-\d{2}-[a-z0-9-]+\.md)$', re.M)
PRODUCTION_URLS = {f'https://github.com/{GH_REPO}.git', f'https://github.com/{GH_REPO}',
                   f'git@github.com:{GH_REPO}.git', f'git@github.com:{GH_REPO}', f'ssh://git@github.com/{GH_REPO}.git'}


def run(*command, cwd=None, timeout=120):
    proc = subprocess.run(command, cwd=cwd, capture_output=True, text=True, timeout=timeout)
    if proc.returncode:
        raise ValueError(f'{command[0]} failed ({proc.returncode}): {proc.stderr.strip() or proc.stdout.strip()}')
    return proc.stdout.strip()


def git(repo, *args, timeout=120):
    return run('git', '-C', str(repo), '-c', 'core.hooksPath=/dev/null', *args, timeout=timeout)


def read_item(queue_path, item_id, now):
    items = json.loads(queue_path.read_text(encoding='utf-8'))['items']
    targets = [i for i in items if isinstance(i, dict) and i.get('id') == item_id]
    if len(targets) != 1:
        raise ValueError('queue must contain exactly one matching item ID')
    item = targets[0]
    if item.get('platform') != 'blog':
        raise ValueError('platform must be blog')
    if item.get('status') != 'approved':
        raise ValueError('status must be approved')
    review = item.get('human_review')
    if not isinstance(review, dict) or review.get('decision') != 'approved':
        raise ValueError('human_review.decision must be approved')
    if not blog_is_due(item, now):
        raise ValueError('scheduled_at must be valid and no later than current Beijing time')
    return item, items


def check_frequency(items, now):
    week, day = blog_frequency(items, now, statuses={'published'})
    if day:
        raise ValueError('博客当天已发布 1 篇（北京时间），请重新排期')
    if week >= 3:
        raise ValueError('博客本周已发布 3 篇（北京时间），请重新排期')


def load_assets(item, root, slug):
    root = root.resolve()
    images = item.get('images')
    if images is None:
        return {}, {}
    if not isinstance(images, list):
        raise ValueError('images must be a list of asset paths')
    files, links, basenames = {}, {}, set()
    for raw in images:
        if not isinstance(raw, str) or not raw or '\\' in raw or any(not SAFE_IMAGE.fullmatch(p) for p in raw.split('/')):
            raise ValueError('images must contain safe relative asset paths')
        source = (root / raw).resolve()
        if not source.is_relative_to(root) or not source.is_file():
            raise ValueError(f'asset missing or outside assets-dir: {raw}')
        basename = Path(raw).name
        if basename.casefold() in basenames:
            raise ValueError(f'duplicate asset filename: {basename}')
        basenames.add(basename.casefold())
        dest = f'images/{slug}/{basename}'
        files[dest] = source.read_bytes()
        for ref in (raw, basename, 'queue-assets/' + raw, 'api/queue-assets/' + raw):
            links[ref] = '/' + dest
    return files, links


def render_post(item, assets_dir):
    fields = sanitize_blog_fields(item, strict=True)
    title, body = item.get('title'), item.get('body')
    if (not isinstance(title, str) or not title.strip() or title.splitlines() != [title]
            or len(title) > 200 or any(ord(c) < 32 or ord(c) == 127 for c in title)):
        raise ValueError('title must be nonempty single-line text (up to 200 characters)')
    for key in ('slug', 'description'):
        if not fields[key]:
            raise ValueError(f'{key} must be nonempty')
    if not isinstance(body, str) or not body.strip():
        raise ValueError('body must be nonempty')
    body = body.strip().replace('\r\n', '\n')
    if re.match(r'\A---[ \t]*(?:\n|$)', body):
        raise ValueError('body must not contain its own YAML frontmatter')
    markers = blog_wechat_markers('\n'.join([title, fields['description'], body]))
    if markers:
        raise ValueError('公众号残留: ' + ', '.join(markers))
    assets, links = load_assets(item, assets_dir, fields['slug'])

    def image_url(match):
        path = unquote(match['url']).removeprefix('./').lstrip('/')
        return match['start'] + links.get(path, match['url']) + match['end']

    # Rewrite only destinations for images, never plain-text mentions or external URLs.
    body = re.sub(r'(?P<start>!\[[^\]\n]*\]\(\s*<?)(?P<url>[^\s<>)]+)(?P<end>>?)', image_url, body)
    body = re.sub(r'(?P<start><img\b[^>]*?\s+src=[\"\'])(?P<url>[^\"\'<>]+)(?P<end>[\"\'])',
                  image_url, body, flags=re.I)
    if '<!--more-->' not in body:
        # A leading heading is not an intro paragraph. Never split fenced code.
        intro = re.search(r'(?m)^(?!\s)(?![#>`~|]|[-*+]\s|\d+\.\s|<).*\S', body)
        if intro and not re.search(r'(?m)^ {0,3}(?:`{3,}|~{3,})', body[:intro.start()]):
            end = re.search(r'\n[ \t]*\n|\n(?= {0,3}#{1,6}\s)', body[intro.start():])
            pos = intro.start() + end.start() if end else len(body)
        else:
            pos = 0
        body = '\n\n'.join(part for part in (body[:pos].rstrip(), '<!--more-->', body[pos:].lstrip()) if part)
    metadata = dict(layout='post', title=title.strip(), description=fields['description'],
                    category=fields['category'], comments=True, tags=_sanitize_topics(item.get('topics', item.get('tags'))))
    # JSON strings/lists are valid YAML; emit actual Unicode, not JSON surrogate pairs.
    yaml_block = '\n'.join(f'{k}: {json.dumps(v, ensure_ascii=False)}' for k, v in metadata.items())
    yaml_block = yaml_block.translate({ord(c): f'\\u{ord(c):04x}' for c in '\x85\u2028\u2029'})
    try:
        import yaml
    except ImportError as exc:
        raise ValueError('PyYAML is required: python3 -m pip install PyYAML') from exc
    # Parse the exact block with a safe parser, and compare all fields/types to expected values.
    if yaml.safe_load(yaml_block) != metadata:
        raise ValueError('generated YAML frontmatter failed validation')
    date = parse_blog_time(item['scheduled_at']).date()
    path = f'_posts/{date.isoformat()}-{fields["slug"]}.md'
    url = f'{SITE}/{date:%Y/%m}/{fields["slug"]}.html'
    post = f'---\n{yaml_block}\n---\n\n{{% include JB/setup %}}\n\n{body}\n'
    return path, url, {path: post.encode('utf-8'), **assets}


def check_remote(repo, remote, branch, skip):
    if not SAFE_REMOTE.fullmatch(remote) or branch.startswith('-') or branch == 'HEAD':
        raise ValueError('invalid remote or branch name')
    git(repo, 'check-ref-format', f'refs/heads/{branch}')
    fetch = git(repo, 'remote', 'get-url', '--all', remote).splitlines()
    push = git(repo, 'remote', 'get-url', '--push', '--all', remote).splitlines()
    if len(fetch) != 1 or fetch != push:
        raise ValueError('fetch and push must use the same single remote URL')
    if skip:
        # Skip verification is exclusively for a local bare remote; never an opt-out on GitHub.
        target = Path(fetch[0])
        if not target.is_absolute() or not target.is_dir() or git(target, 'rev-parse', '--is-bare-repository') != 'true':
            raise ValueError('--skip-remote-verify requires an absolute local bare remote')
    elif fetch[0] not in PRODUCTION_URLS or branch != 'master':
        raise ValueError('online verification requires the canonical Pages repository and master branch')


def safe_checkout_path(worktree, rel):
    path = worktree / rel
    for candidate in (path, *path.parents):
        if candidate == worktree:
            break
        if candidate.is_symlink():
            raise ValueError(f'refusing checkout symlink: {rel}')
    return path


def push_post(args, item, now, items, post_path, files):
    repo = args.blog_repo.resolve()
    check_remote(repo, args.remote, args.branch, args.skip_remote_verify)
    ref = f'refs/remotes/{args.remote}/{args.branch}'
    remote_head = f'refs/heads/{args.branch}'

    def fetch():
        git(repo, 'fetch', '--no-tags', args.remote, f'+{remote_head}:{ref}')
        return git(repo, 'rev-parse', ref)

    def receipts(head, queue_items):
        seen = {r['id'] for r in queue_items if isinstance(r, dict) and r.get('status') == 'published' and 'id' in r}
        log = git(repo, 'log', '--fixed-strings', '--grep=RSS-Pal-Blog:', '--format=%H%n%B', head)
        additional = []
        for item_id, at, name in RECEIPT.findall(log):
            if item_id == item['id'] and name != Path(post_path).name:
                raise ValueError('this queue item has already been pushed under another article path')
            if item_id not in seen and item_id != item['id']:
                additional.append(dict(platform='blog', status='published', publish_result={'published_at': at}))
                seen.add(item_id)
        return [*queue_items, *additional]

    def check_existing(head, worktree):
        path = safe_checkout_path(worktree, post_path)
        if not path.exists():
            return None
        sha = git(repo, 'log', '-1', '--format=%H', head, '--', post_path)
        receipt = RECEIPT.search(git(repo, 'show', '-s', '--format=%B', sha))
        if (not receipt or receipt.group(1) != item['id'] or receipt.group(3) != path.name
                or not all((target := safe_checkout_path(worktree, rel)).is_file() and target.read_bytes() == contents
                           for rel, contents in files.items())):
            raise ValueError(f'target article already exists; refusing overwrite: {post_path}')
        return sha

    head = fetch()
    check_frequency(receipts(head, items), now)
    with tempfile.TemporaryDirectory(prefix='rss-pal-blog-') as tmp:
        worktree = Path(tmp) / 'checkout'
        added = False
        try:
            git(repo, 'worktree', 'add', '--detach', str(worktree), head)
            added = True
            existing = check_existing(head, worktree)
            if existing:
                return existing
            for rel, contents in files.items():
                dest = safe_checkout_path(worktree, rel)
                if dest.exists():
                    raise ValueError(f'target asset already exists: {rel}')
                dest.parent.mkdir(parents=True, exist_ok=True)
                dest.write_bytes(contents)
            deps = worktree / 'node_modules'
            if not deps.exists() and not deps.is_symlink() and (repo / 'node_modules').is_dir():
                # Isolate npm writes too; the source checkout stays unmodified.
                shutil.copytree(repo / 'node_modules', deps, symlinks=True)
            if (worktree / 'package.json').is_file() and deps.is_dir():
                run('npm', 'test', cwd=worktree, timeout=300)
                print('npm test: passed', file=sys.stderr)
            else:
                print('npm test: skipped (no package.json or node_modules)', file=sys.stderr)
            for rel, expected in files.items():
                if safe_checkout_path(worktree, rel).read_bytes() != expected:
                    raise ValueError(f'validation changed planned file: {rel}')
            git(worktree, 'add', '--', *files)
            if set(git(worktree, 'diff', '--cached', '--name-only').splitlines()) != set(files):
                raise ValueError('staged paths do not match the intended post and assets')
            latest = fetch()
            current_now = now if args.now else datetime.now(CST)
            current, current_items = read_item(args.queue_path, item['id'], current_now)
            if current != item or render_post(current, args.assets_dir)[2] != files:
                raise ValueError('queue item or assets changed during validation; retry after review')
            check_frequency(receipts(latest, current_items), current_now)
            git(worktree, 'commit', '-m', f'Publish blog post: {item["title"].strip()}', '-m',
                f'RSS-Pal-Blog: {item["id"]} {current_now.isoformat(timespec="seconds")} {Path(post_path).name}')
            if latest != head:
                git(worktree, 'rebase', latest)
            tip = git(worktree, 'rev-parse', 'HEAD')
            sha = check_existing(tip, worktree)
            if not sha:
                raise ValueError('article or commit receipt missing after rebase')
            if tip != latest:
                git(worktree, 'push', '--no-follow-tags', '--recurse-submodules=no', args.remote, f'HEAD:{remote_head}')
            return sha
        finally:
            if added:
                try:
                    git(repo, 'worktree', 'remove', '--force', str(worktree))
                finally:
                    # Expire only stale entries, never prune another active worktree.
                    git(repo, 'worktree', 'prune')


def verify_pages(sha, url):
    deadline = time.monotonic() + 900
    while time.monotonic() < deadline:
        runs = json.loads(run('gh', 'run', 'list', '-R', GH_REPO, '--workflow', 'jekyll.yml',
                              '--commit', sha, '--event', 'push', '--json', 'headSha,name,status,conclusion,url'))
        match = next((r for r in runs if r['headSha'] == sha and r['name'] == 'Build and deploy Pages'), None)
        if match and match['status'] == 'completed':
            if match['conclusion'] != 'success':
                raise ValueError(f'Pages run {match["conclusion"]}: {match["url"]}')
            break
        time.sleep(10)
    else:
        raise ValueError(f'Pages workflow not successful before timeout for {sha}')
    deadline = time.monotonic() + 300
    while time.monotonic() < deadline:
        try:
            marker = run('curl', '-fsS', '--max-time', '15', f'{SITE}/logseq-publisher-health.txt?sha={quote(sha)}')
            if sha in marker.split() and run('curl', '-sS', '--max-time', '15', '-o', '/dev/null',
                                             '-w', '%{http_code}', url) == '200':
                return match['url']
        except ValueError:
            pass
        time.sleep(10)
    raise ValueError(f'Pages health SHA or article HTTP 200 not observed: {match["url"]}')


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--item-id', required=True)
    parser.add_argument('--queue-path', type=Path, default=ROOT / '.orca-workflow/publish-queue.json')
    parser.add_argument('--blog-repo', type=Path, default=BLOG_REPO)
    parser.add_argument('--remote', default='origin')
    parser.add_argument('--branch', default='master')
    parser.add_argument('--assets-dir', type=Path, default=ROOT / '.orca-workflow/queue-assets')
    parser.add_argument('--dry-run', action='store_true', help='validate without accessing the blog repository')
    parser.add_argument('--skip-remote-verify', action='store_true', help='only allowed for an absolute local bare remote')
    parser.add_argument('--now', help='ISO timestamp for dry runs or local bare remote tests')
    args = parser.parse_args(argv)
    try:
        if not SAFE_ID.fullmatch(args.item_id):
            raise ValueError('invalid item ID')
        now = parse_blog_time(args.now) if args.now else datetime.now(CST)
        if now is None:
            raise ValueError('invalid --now timestamp')
        item, items = read_item(args.queue_path, args.item_id, now)
        check_frequency(items, now)
        path, url, files = render_post(item, args.assets_dir)
        result = dict(commit_sha=None, post_path=path, url=url, workflow_run_url=None, verified=False)
        if not args.dry_run:
            if args.now and not args.skip_remote_verify:
                raise ValueError('--now cannot override the clock for a real publish')
            result['commit_sha'] = push_post(args, item, now, items, path, files)
            if not args.skip_remote_verify:
                try:
                    result['workflow_run_url'] = verify_pages(result['commit_sha'], url)
                    result['verified'] = True
                except (ValueError, OSError, subprocess.SubprocessError) as exc:
                    print(json.dumps(result, ensure_ascii=False))
                    raise ValueError(f'commit reached remote but verification failed: {exc}') from exc
        print(json.dumps(result, ensure_ascii=False))
        return 0
    except (ValueError, OSError, KeyError, TypeError, subprocess.SubprocessError) as exc:
        print(f'blog publish: {exc}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
