# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Tests of site/src/whats_new.py: the Atom feed's required elements
(RFC 4287), its RFC 3339 dates, escaping, ids that do not move with the
site's address, final versions only, and the hero badge's check.

    python3 -m unittest discover -s site/src -p '*_test.py'
"""
import pathlib, re, sys, tempfile, unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import whats_new

A = '{http://www.w3.org/2005/Atom}'
EN = '''---
version: {v}
date: {d}
---

## Highlights

- The Mécano <b>reads</b> & [proposes](https://example.org/a?b=1&c=2), `make demo-up`.
- A [bad link](javascript:void) and **bold**.

## Roles and levels

- The Mécano reaches Apprentice.

## What comes next

- **Done**: one.
- **Now**: two.
- **Next**: three.
- **Later**: four.
'''


class WhatsNew(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        (self.root / 'docs' / 'whats-new').mkdir(parents=True)
        (self.root / 'site' / 'src' / 'whats-new').mkdir(parents=True)
        for v, d in (('0.6.0', '2026-12-10'), ('0.10.0', '2027-03-01')):
            (self.root / 'docs' / 'whats-new' / f'{v}.md').write_text(EN.format(v=v, d=d))
            (self.root / 'site' / 'src' / 'whats-new' / f'{v}.fr.md').write_text(EN.format(v=v, d=d))
        # Not entries: the README, a release candidate.
        (self.root / 'docs' / 'whats-new' / 'README.md').write_text('# What is new\n')
        (self.root / 'docs' / 'whats-new' / '0.7.0-rc.1.md').write_text(EN.format(v='0.7.0-rc.1', d='2027-01-01'))

    def tearDown(self):
        self.tmp.cleanup()

    def feed(self, lang='en', site='https://example.org/site'):
        return ET.fromstring(whats_new.feed(lang, whats_new.entries(self.root, lang), site, '2026-11-26').encode())

    def test_entries_final_versions_newest_first(self):
        self.assertEqual([e[0] for e in whats_new.entries(self.root, 'en')], ['0.10.0', '0.6.0'])
        self.assertEqual([e[0] for e in whats_new.entries(self.root, 'fr')], ['0.10.0', '0.6.0'])

    def test_feed_required_elements(self):
        f = self.feed()
        self.assertEqual(f.tag, A + 'feed')
        for name in ('id', 'title', 'updated', 'author'):
            self.assertIsNotNone(f.find(A + name), name)
        self.assertIsNotNone(f.find(A + 'author/' + A + 'name'))
        rels = {l.get('rel'): l.get('href') for l in f.findall(A + 'link')}
        self.assertEqual(rels, {'self': 'https://example.org/site/en/feed.xml', 'alternate': 'https://example.org/site/en/whats-new/'})
        self.assertEqual(f.find(A + 'updated').text, '2027-03-01T00:00:00Z')
        es = f.findall(A + 'entry')
        self.assertEqual(len(es), 2)
        for e in es:
            for name in ('id', 'title', 'updated', 'content'):
                self.assertIsNotNone(e.find(A + name), name)
            self.assertEqual(e.find(A + 'content').get('type'), 'html')
            self.assertEqual(e.find(A + 'link').get('rel'), 'alternate')

    def test_dates_are_rfc3339(self):
        f = self.feed()
        for u in f.iter(A + 'updated'):
            self.assertRegex(u.text, r'^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$')

    def test_ids_do_not_move_with_the_site(self):
        ids = lambda f: [i.text for i in f.iter(A + 'id')]
        self.assertEqual(ids(self.feed(site='https://example.org/site')), ids(self.feed(site='https://takecare.example')))
        self.assertEqual(ids(self.feed('fr'))[1], 'tag:agaetis-it.github.io,2026:takecare-agents/fr/0.10.0')

    def test_escaping(self):
        content = self.feed().find(A + 'entry/' + A + 'content').text
        self.assertIn('&lt;b&gt;reads&lt;/b&gt; &amp;', content)
        self.assertIn('<a href="https://example.org/a?b=1&amp;c=2">proposes</a>', content)
        self.assertIn('<code>make demo-up</code>', content)
        self.assertIn('<b>bold</b>', content)
        self.assertNotIn('javascript:', content)
        self.assertIn('A bad link and', content)

    def test_no_entry(self):
        empty = pathlib.Path(self.tmp.name) / 'empty'
        empty.mkdir()
        f = ET.fromstring(whats_new.feed('en', whats_new.entries(empty, 'en'), 'https://e.org', '2026-11-26').encode())
        self.assertEqual(f.find(A + 'updated').text, '2026-11-26T00:00:00Z')
        self.assertEqual(f.findall(A + 'entry'), [])

    def test_page(self):
        p = whats_new.page('fr', whats_new.entries(self.root, 'fr'), 'https://e.org', '', 'x')
        self.assertIn('<article id="v0.10.0">', p)
        self.assertLess(p.index('id="v0.10.0"'), p.index('id="v0.6.0"'))
        self.assertIn('<h3>Highlights</h3>', p)
        self.assertNotIn('<b>reads</b>', p)

    def test_badge(self):
        whats_new.check_badge(self.root, '0.5.0')  # before 0.6.0: no file needed
        whats_new.check_badge(self.root, '0.6.0')
        with self.assertRaises(SystemExit):
            whats_new.check_badge(self.root, '0.6.1')
        (self.root / 'docs' / 'whats-new' / '0.6.1.md').write_text(EN.format(v='0.6.1', d='2026-12-20'))
        with self.assertRaisesRegex(SystemExit, r'0\.6\.1\.fr\.md is missing'):
            whats_new.check_badge(self.root, '0.6.1')

    def test_wrong_front_matter(self):
        (self.root / 'docs' / 'whats-new' / '0.8.0.md').write_text(EN.format(v='0.8.1', d='2027-02-01'))
        with self.assertRaises(SystemExit):
            whats_new.entries(self.root, 'en')


if __name__ == '__main__':
    unittest.main()
