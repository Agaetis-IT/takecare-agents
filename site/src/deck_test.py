# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Tests of the deck's data: the same 63 cards in French and in English,
both images of every card, a band for every role row, and the old card
addresses (renamed keys) landing on a card that exists.

    python3 -m unittest discover -s site/src -p '*_test.py'
"""
import json, pathlib, re, unittest

SRC = pathlib.Path(__file__).resolve().parent
IMG = SRC.parent / 'assets' / 'img'


def cards(lang):
    """The CARDS object of data.<lang>.js: one card per line, JSON."""
    text = (SRC / f'data.{lang}.js').read_text(encoding='utf-8')
    body = re.search(r'^const CARDS = \{\n(.*?)\n\};$', text, re.S | re.M)
    if body is None:
        raise AssertionError(f'data.{lang}.js: no CARDS object')
    return json.loads('{' + body.group(1) + '}')


def js_object(name, text):
    """A one-line object literal of the template or the data, keys quoted or not."""
    m = re.search(r'^const ' + name + r' = (\{.*\});$', text, re.M)
    if m is None:
        raise AssertionError(f'no one-line {name} object')
    return json.loads(re.sub(r'([{,]\s*)([A-Za-z_][\w-]*)\s*:', r'\1"\2":', m.group(1)))


class Deck(unittest.TestCase):
    def setUp(self):
        self.fr, self.en = cards('fr'), cards('en')
        self.template = (SRC / 'template.html').read_text(encoding='utf-8')

    def test_same_63_cards_in_both_languages(self):
        self.assertEqual(len(self.fr), 63)
        self.assertEqual(list(self.fr), list(self.en))
        for k in self.fr:
            for field in ('fam', 'of', 'owner', 'members', 'avec'):
                self.assertEqual(self.fr[k].get(field), self.en[k].get(field), f'{k}.{field}')

    def test_every_card_has_its_recto_and_verso(self):
        for k in self.fr:
            for name in (f'{k}.webp', f'{k}-verso.webp'):
                p = IMG / name
                self.assertTrue(p.is_file() and p.stat().st_size > 0, name)

    def test_renamed_keys_land_on_a_card(self):
        alias = js_object('ALIAS', self.template)
        self.assertEqual(alias.get('plan'), 'programme')
        self.assertEqual(alias.get('echeancier'), 'planning')
        self.assertEqual(alias.get('sifflet'), 'bip')
        for old, new in alias.items():
            self.assertNotIn(old, self.fr, f'{old} is still a card')
            self.assertIn(new, self.fr, f'{old} -> {new}: no such card')

    def test_every_role_row_has_a_band(self):
        band = js_object('BAND', self.template)
        for lang in ('fr', 'en'):
            rows = js_object('ROWS', (SRC / f'data.{lang}.js').read_text(encoding='utf-8'))
            for fam, keys in rows.items():
                for k in keys:
                    self.assertEqual(self.fr[k]['fam'], fam, k)
                    self.assertIn(k, band, k)


if __name__ == '__main__':
    unittest.main()
