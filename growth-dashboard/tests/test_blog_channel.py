import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime
from unittest.mock import patch
import importlib.util

import publish_queue as queue
from ops_parser import _detect_platform_key
from review_dialogue import DialogueConfig, build_first_prompt
from review_notify import Feishu

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / '.orca-workflow/publish_blog_post.py'
NOW = datetime(2026, 12, 25, 18, tzinfo=queue.CST)
ITEM = dict(id='blog-test', platform='blog', title='文字："引号" 🔧', slug='rss-fulltext-cleaning',
            description='博客摘要：保留格式', topics=['RSS', '效率'], category='projects',
            body='这是首段。\n\n## 详情\n\n![图](nested/plot.png)',
            scheduled_at='2026-12-24 18:00', status='approved', require_human_approval=False,
            human_review={'decision': 'approved'})


def git(repo, *args):
    return subprocess.check_output(['git', '-C', str(repo), *args], text=True).strip()


class BlogTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.queue_file = self.root / 'publish-queue.json'
        self.assets = self.root / 'queue-assets'
        self.item = copy.deepcopy(ITEM)

    def write_queue(self, *items):
        self.queue_file.write_text(json.dumps({'items': items}, ensure_ascii=False))

    def cli(self, repo=None, *args):
        return subprocess.run([sys.executable, str(SCRIPT), '--item-id', self.item['id'],
                               '--queue-path', str(self.queue_file), '--blog-repo', str(repo or self.root / 'ABSENT'),
                               '--assets-dir', str(self.assets), '--now', NOW.isoformat(), *args],
                              capture_output=True, text=True, timeout=90)

    def test_create_update_approval_and_digest(self):
        self.assertTrue(queue.requires_human_approval(self.item))
        created = queue.create_queue_item(str(self.root), {**self.item, 'category': None, 'topics': None, 'tags': ['RSS']}, NOW)
        self.assertEqual(created['status'], 'pending_review')
        self.assertIsNone(created['human_review']['decision'])
        self.assertEqual(created['category'], 'projects')
        self.assertEqual(created['topics'], ['RSS'])
        digest = queue.review_digest(str(self.root), created)
        for key, val in [('slug', '../oops'), ('description', 'first\nsecond'), ('category', ['not text'])]:
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, key):
                queue.update_queue_item(str(self.root), created['id'], {key: val}, NOW)
        approved = queue.review_queue_item(str(self.root), created['id'], 'approved', now_cst=NOW, expected_digest=digest)
        self.assertTrue(approved['is_due'])
        updated = queue.update_queue_item(str(self.root), created['id'], {'description': '不同摘要', 'reopen': False}, NOW)
        self.assertEqual(updated['status'], 'pending_review')
        self.assertIsNone(updated['human_review']['decision'])
        self.assertNotEqual(queue.review_digest(str(self.root), updated), digest)
        self.assertNotEqual(queue.review_digest(str(self.root), {**created, 'slug':'changed'}), digest)
        self.assertFalse(updated['is_due'])
        converted = queue.create_queue_item(str(self.root), {**self.item, 'id': 'other', 'platform': 'x'}, NOW)
        self.assertEqual(converted['status'], 'approved')
        self.assertEqual(queue.update_queue_item(str(self.root), 'other', {'platform':'blog'}, NOW)['status'], 'pending_review')

    def test_queue_warnings_and_exact_due_time(self):
        self.item.update(body='阅读原文 mmbiz.qpic.cn', slug='', description='', title='',
                         scheduled_at='2026-12-25T10:00:00.500000+00:00')
        self.write_queue(self.item, {**ITEM, 'id':'day2', 'scheduled_at':'2026-12-25 19:00'},
                         {**ITEM, 'id':'day3', 'status':'published'}, {**ITEM, 'id':'day4', 'status':'pending_review'},
                         {**ITEM, 'id':'outside', 'scheduled_at':'2026-12-28 00:00'})
        item = queue.get_queue_item(str(self.root), 'blog-test', NOW)
        self.assertFalse(item['is_due'])
        warnings = ' '.join(item['compliance_warnings'])
        for marker in ('title', 'slug', 'description', '##', '阅读原文', 'mmbiz.qpic.cn', '3 篇', '1 篇'):
            with self.subTest(marker=marker):
                self.assertIn(marker, warnings)

    def test_precheck_blog_and_wechat(self):
        sys.path.insert(0, str(ROOT / '.orca-workflow'))
        self.addCleanup(sys.path.remove, str(ROOT / '.orca-workflow'))
        from check_due_posts import is_due
        self.assertTrue(is_due(self.item, NOW))
        for change in ({'status':'pending_review'}, {'human_review':None}, {'human_review':{'decision':'rejected'}},
                       {'scheduled_at':'2026-12-25T10:00:00.500000+00:00'}):
            self.assertFalse(is_due({**self.item, **change}, NOW))
        self.assertTrue(is_due({**self.item, 'platform':'wechat', 'scheduled_at':'2026-12-26 10:00'}, NOW))

    def test_cli_gates_before_repository_access(self):
        scenarios = [({'platform':'x'}, 'platform'), ({'status':'pending_review'}, 'status'),
                     ({'human_review':{'decision':'rejected'}}, 'human_review'),
                     ({'scheduled_at':'2026-12-25T10:00:00.5+00:00'}, 'scheduled_at'),
                     ({'slug':'../bad'}, 'slug'), ({'description':''}, 'description'), ({'title':''}, 'title'),
                     ({'body':'点个在看'}, '点个在看'), ({'body':'![图](https://mmbiz.qpic.cn/a)'}, 'mmbiz.qpic.cn'),
                     ({'body':'---\nlayout: custom\n---\n正文'}, 'frontmatter'),
                     ({'images':['../../secret.png']}, 'images')]
        for changes, marker in scenarios:
            with self.subTest(changes=changes):
                self.write_queue({**self.item, **changes})
                res = self.cli()
                self.assertNotEqual(res.returncode, 0)
                self.assertIn(marker, res.stderr)
                self.assertNotIn('ABSENT', res.stderr)

    def test_cli_published_frequency_uses_actual_beijing_dates(self):
        records = [{**ITEM, 'id':f'day{i}', 'status':'published', 'scheduled_at':'2026-12-01 10:00',
                    'publish_result':{'published_at': f'2026-12-{i}T16:15:00Z'}} for i in (20, 21, 22)]
        self.write_queue(self.item, *records)
        self.assertIn('3 篇', self.cli().stderr)
        self.write_queue(self.item, {**records[0], 'publish_result':{'published_at':'2026-12-24T16:00:00Z'}})
        self.assertIn('1 篇', self.cli().stderr)
        self.write_queue(self.item, {**records[0], 'publish_result':{'published_at':'2026-12-19T16:00:00Z'}})
        res = self.cli(None, '--dry-run')
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(json.loads(res.stdout)['post_path'], '_posts/2026-12-24-rss-fulltext-cleaning.md')

    def test_skip_verify_rejects_real_origin_before_fetch(self):
        git(self.root, 'init')
        git(self.root, 'remote', 'add', 'origin', 'https://github.com/morefreeze/morefreeze.github.io.git')
        self.write_queue(self.item)
        res = self.cli(self.root, '--skip-remote-verify')
        self.assertNotEqual(res.returncode, 0)
        self.assertIn('requires an absolute local bare remote', res.stderr)
        self.assertEqual(git(self.root, 'for-each-ref', 'refs/remotes/origin'), '')

    def test_verify_pages_checks_exact_successful_commit_and_public_url(self):
        spec = importlib.util.spec_from_file_location('publish_blog_post', SCRIPT)
        publisher = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(publisher)
        sha = 'a' * 40
        url = 'https://blog.morefreeze.top/2026/12/rss-fulltext-cleaning.html'
        match = dict(headSha=sha, name='Build and deploy Pages', status='completed',
                     conclusion='success', url='https://github.com/example/run/1')
        with patch.object(publisher, 'run', side_effect=[json.dumps([{**match,'headSha':'b'*40}, match]), sha, '200']) as run:
            self.assertEqual(publisher.verify_pages(sha, url), match['url'])
        self.assertIn(sha, run.call_args_list[0].args)
        self.assertIn(sha, run.call_args_list[1].args[-1])
        self.assertEqual(run.call_args_list[2].args[-1], url)
        with patch.object(publisher, 'run', return_value=json.dumps([{**match,'conclusion':'failure'}])):
            with self.assertRaisesRegex(ValueError, 'Pages run failure'):
                publisher.verify_pages(sha, url)

    def test_feishu_and_dialogue(self):
        item = {**self.item, 'status':'pending_review', 'compliance_warnings':['排版提示']}
        card = Feishu.__new__(Feishu)
        card.reviewer = 'reviewer'
        rendered = json.dumps(card.build_card(item, {'version':'123'}), ensure_ascii=False)
        prompt = build_first_prompt(item, '改摘要', DialogueConfig(), self.root)
        for layer in (rendered, prompt):
            for marker in ('rss-fulltext-cleaning', '博客摘要', 'projects', '排版提示'):
                self.assertIn(marker, layer)
        self.assertIn('博客 (blog.morefreeze.top)', rendered)
        self.assertIn('通过', rendered)
        self.assertIn('驳回', rendered)

    def test_web_edit_and_render(self):
        static = ROOT / 'growth-dashboard/static'
        for name in ('app.js','review.js'):
            text = (static / name).read_text()
            for token in ('博客 (blog.morefreeze.top)', 'blog', 'slug', 'category', 'description', 'compliance_warnings'):
                self.assertIn(token, text)
        self.assertIn('<option value="blog">', (static / 'index.html').read_text())
        self.assertEqual(_detect_platform_key('博客 (blog.morefreeze.top)'), 'blog')
        if os.environ.get('BLOG_E2E_SOURCE'):
            deps = Path(os.environ['BLOG_E2E_SOURCE']) / 'node_modules'
            res = subprocess.run(['node', str(Path(__file__).with_name('blog_ui.cjs'))],
                                 input=json.dumps({**self.item, 'can_edit':True, 'compliance_warnings':['博客排版提醒']}),
                                 env={**os.environ, 'NODE_PATH':str(deps)}, capture_output=True, text=True, timeout=15)
            self.assertEqual(res.returncode, 0, res.stderr)

    def test_bare_remote_end_to_end(self):
        repo, bare = self.root / 'blog', self.root / 'remote.git'
        source = Path(os.environ['BLOG_E2E_SOURCE']) if 'BLOG_E2E_SOURCE' in os.environ else None
        deps = source / 'node_modules' if source else None
        if source:
            git(self.root, 'clone', '--local', '--no-hardlinks', str(source), str(repo))
            self.assertIsNotNone(deps)
            self.assertTrue(deps.is_dir(), 'install blog npm dependencies before real-repo E2E')
            (repo / 'node_modules').symlink_to(deps, target_is_directory=True)
        else:
            git(self.root, 'init', '-b', 'master', str(repo))
            git(repo, 'config', 'user.name', 'Blog Test')
            git(repo, 'config', 'user.email', 'test@example.com')
            (repo / 'package.json').write_text(json.dumps({'scripts': {'test':'node --version'}}))
            (repo / 'node_modules').mkdir()
            (repo / '.gitignore').write_text('node_modules\n')
            git(repo, 'add', '--', 'package.json', '.gitignore')
            git(repo, 'commit', '-m', 'Fixture')
        git(repo, 'config', 'user.name', 'Blog Test')
        git(repo, 'config', 'user.email', 'test@example.com')
        git(self.root, 'init', '--bare', str(bare))
        git(repo, 'remote', 'add', 'sandbox', str(bare))
        git(repo, 'push', 'sandbox', 'master')
        baseline = git(repo, 'rev-parse', 'HEAD')
        (repo / 'draft.txt').write_bytes(b'local draft')
        initial = (git(repo, 'status', '-sb'), git(repo, 'worktree', 'list'))
        self.item['images'] = ['nested/plot.png']
        (self.assets / 'nested').mkdir(parents=True)
        (self.assets / 'nested/plot.png').write_bytes(b'test image')
        self.write_queue(self.item)
        res = self.cli(repo, '--remote', 'sandbox', '--skip-remote-verify')
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn('npm test: passed', res.stderr)
        result = json.loads(res.stdout)
        self.assertFalse(result['verified'])
        sha = git(bare, 'rev-parse', 'master')
        self.assertEqual(result['commit_sha'], sha)
        self.assertEqual(result['url'], 'https://blog.morefreeze.top/2026/12/rss-fulltext-cleaning.html')
        self.assertEqual(git(bare, 'rev-parse', sha + '^'), baseline)
        image = 'images/rss-fulltext-cleaning/plot.png'
        post = '_posts/2026-12-24-rss-fulltext-cleaning.md'
        self.assertEqual(set(git(bare, 'diff-tree', '--no-commit-id', '--name-only', '-r', sha).splitlines()), {post, image})
        self.assertEqual(git(bare, 'show', f'{sha}:{image}'), 'test image')
        text = git(bare, 'show', f'{sha}:{post}')
        import yaml
        self.assertEqual(yaml.safe_load(text.split('---\n', 2)[1]), {
            'layout':'post', 'title':ITEM['title'], 'category':'projects', 'description':ITEM['description'],
            'comments':True, 'tags':['RSS', '效率']})
        self.assertIn('这是首段。\n\n<!--more-->\n\n## 详情', text)
        self.assertIn('![图](/images/rss-fulltext-cleaning/plot.png)', text)
        # The remote receipt fills the window before the external executor updates the queue.
        self.write_queue({**self.item, 'id':'different', 'slug':'second'})
        blocked = subprocess.run([sys.executable, str(SCRIPT), '--item-id', 'different',
                                  '--queue-path', str(self.queue_file), '--blog-repo', str(repo), '--remote', 'sandbox',
                                  '--assets-dir', str(self.assets), '--now', NOW.isoformat(), '--skip-remote-verify'],
                                 capture_output=True, text=True, timeout=60)
        self.assertIn('1 篇', blocked.stderr)
        self.assertEqual(git(bare, 'rev-parse', 'master'), sha)
        self.write_queue(self.item)
        retry = self.cli(repo, '--remote', 'sandbox', '--skip-remote-verify')
        self.assertEqual(retry.returncode, 0, retry.stderr)
        self.assertEqual(json.loads(retry.stdout)['commit_sha'], sha)
        self.item['description'] = 'changed'
        self.write_queue(self.item)
        conflict = self.cli(repo, '--remote', 'sandbox', '--skip-remote-verify')
        self.assertNotEqual(conflict.returncode, 0)
        self.assertEqual(git(bare, 'rev-parse', 'master'), sha)
        self.assertEqual((git(repo, 'status', '-sb'), git(repo, 'worktree', 'list')), initial)
        self.assertEqual((repo / 'draft.txt').read_bytes(), b'local draft')
        print(f'bare E2E: {baseline} -> {sha}; only {post}, {image}; npm passed; original checkout/worktrees unchanged')
