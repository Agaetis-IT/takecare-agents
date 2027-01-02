# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Tests of the deck's data: the same 69 product cards in French and in
English and no other, the front image of every card and no back image, a band
for every role row, and the old card addresses (renamed keys) landing on a
card that exists.

    python3 -m unittest discover -s site/src -p '*_test.py'
"""
import json, pathlib, re, unittest

import build
from kind_cards import cards

SRC = pathlib.Path(__file__).resolve().parent
IMG = SRC.parent / 'assets' / 'img'

# The product's cards, in deck order. The deck holds these and nothing else:
# any other key, in the cards or in a relation between them, fails below.
PRODUCT = '''
fam-agent doc kine mecano coach nutri guide intendant
fam-guard ranger psy pisteur
fam-outil bip moniteur table catalogues chrono balance boussole corde
jumelles dossard journal barometre dynamite
fam-rapport ordonnance bilan visite score pesee itineraire releve trace
observation bulletin
fam-consigne trousse reeduc planning programme ration topo carte registre
balises therapie permis
fam-lieu campdebase terrain archives reserve sac
fam-ground kubernetes azure aws gcp vsphere
fam-exo relais bootcamp stresstest
fam-hum plateforme equipes talkie
'''.split()

# The roles in the order every list of the site follows, decided by the product
# owner: the agents by pillar (Heal, Prepare, Govern), then the guardrails.
AGENTS = ['doc', 'kine', 'mecano', 'coach', 'nutri', 'guide', 'intendant']
GUARDS = ['ranger', 'psy', 'pisteur']


def js_object(name, text):
    """A one-line object literal of the template or the data, keys quoted or not."""
    m = re.search(r'^const ' + name + r' = (\{.*\});$', text, re.M)
    if m is None:
        raise AssertionError(f'no one-line {name} object')
    return json.loads(re.sub(r'([{,]\s*)([A-Za-z_][\w-]*)\s*:', r'\1"\2":', m.group(1)))


def rows(lang):
    return js_object('ROWS', (SRC / f'data.{lang}.js').read_text(encoding='utf-8'))


class Deck(unittest.TestCase):
    def setUp(self):
        self.fr, self.en = cards('fr'), cards('en')
        self.template = (SRC / 'template.html').read_text(encoding='utf-8')

    def test_same_69_cards_in_both_languages(self):
        self.assertEqual(len(PRODUCT), 69)
        self.assertEqual(list(self.fr), PRODUCT)
        self.assertEqual(list(self.en), PRODUCT)
        for k in self.fr:
            for field in ('fam', 'of', 'owner', 'members', 'avec', 'outils', 'rapport', 'consignes'):
                self.assertEqual(self.fr[k].get(field), self.en[k].get(field), f'{k}.{field}')

    def test_the_roles_keep_one_order_in_both_languages(self):
        for lang, deck in (('fr', self.fr), ('en', self.en)):
            self.assertEqual(rows(lang), {'agent': AGENTS, 'guard': GUARDS}, lang)
            self.assertEqual([k for k, c in deck.items() if c['fam'] in ('agent', 'guard')], AGENTS + GUARDS, lang)
            # the tools, reports and instructions follow their agent, the guardrails' after the agents'
            for fam in ('outil', 'rapport', 'consigne'):
                owners = [(AGENTS + GUARDS).index(c['owner']) for c in deck.values() if c['fam'] == fam]
                self.assertEqual(len(set(owners)), 10, f'{lang}: {fam}')
                self.assertEqual(owners, sorted(owners), f'{lang}: {fam}')
            # and so do the tools a ground's card shows
            tools = deck['fam-outil']['members']
            for k in deck['fam-ground']['members']:
                self.assertEqual(deck[k]['avec'], [x for x in tools if x in deck[k]['avec']], f'{lang}: {k}')

    def test_the_pages_list_the_roles_in_that_order(self):
        names = ['Doc', 'Kiné', 'Mécano', 'Coach', 'Nutri', 'Guide', 'Intendant', 'Ranger', 'Psy', 'Pisteur']
        for lang, page in (('fr', self.template), ('en', build.english(self.template))):
            lists = {
                'badge': r'<b class="m">v[^<]* · ([^<]*)</b>',
                'staff': r'(?:Le staff|The staff)</p>.*?<p class="lead">[^.]*\.([^;]*);',
                'agents': r'(?:Disponibles :|Available:) (le Doc|the Doc)(.*?)</p>',
                'chart': r'<b>(?:Disponible :|Available:)</b>(.*?)(?:Dossard|Bib)',
                'models': r'^  const mb = (.*)$',
                'benches': r'(?s)(make demo-bench N=5.*?)make demo-reset',
            }
            for where, pattern in lists.items():
                m = re.search(pattern, page, re.M)
                self.assertIsNotNone(m, f'{lang}: {where}')
                said = re.findall('|'.join(names), ''.join(m.groups()))
                got = [names.index(n) for n in dict.fromkeys(said)]
                self.assertGreater(len(got), 2, f'{lang}: {where}')
                self.assertEqual(got, sorted(got), f'{lang}: {where} says {said}')
            self.assertIn('${["doc","kine","mecano","coach","nutri","guide"].map(pk)', page, lang)
            self.assertIn('${who(["doc","kine","mecano","coach","nutri","guide","intendant"])}', page, lang)

    def test_every_relation_names_a_product_card(self):
        for lang, deck in (('fr', self.fr), ('en', self.en)):
            refs = [(f'ROWS.{fam}', x) for fam, keys in rows(lang).items() for x in keys]
            for k, c in deck.items():
                for field in ('members', 'avec', 'outils', 'consignes'):
                    refs += [(f'{k}.{field}', x) for x in c.get(field, [])]
                refs += [(f'{k}.{field}', c[field]) for field in ('owner', 'rapport') if field in c]
            self.assertGreater(len(refs), 69)
            for where, x in refs:
                self.assertIn(x, PRODUCT, f'{lang}: {where}')

    def test_every_family_opens_on_its_card(self):
        famkey = js_object('FAMKEY', self.template)
        self.assertEqual(set(famkey.values()), {k for k in PRODUCT if k.startswith('fam-')})
        for fam, key in famkey.items():
            self.assertEqual(self.fr[key]['of'], fam)
            self.assertEqual(self.fr[key]['members'], [k for k in PRODUCT if self.fr[k]['fam'] == fam])

    def test_every_card_has_its_front_image_and_no_back(self):
        for k in PRODUCT:
            p = IMG / f'{k}.webp'
            self.assertTrue(p.is_file() and p.stat().st_size > 0, p.name)
        self.assertEqual([p.name for p in IMG.rglob('*-verso*')], [])
        self.assertNotIn('-verso', self.template)

    def test_renamed_keys_land_on_a_card(self):
        alias = js_object('ALIAS', self.template)
        self.assertEqual(alias.get('plan'), 'programme')
        self.assertEqual(alias.get('echeancier'), 'planning')
        self.assertEqual(alias.get('sifflet'), 'bip')
        for old, new in alias.items():
            self.assertNotIn(old, self.fr, f'{old} is still a card')
            self.assertIn(new, self.fr, f'{old} -> {new}: no such card')

    def test_status_and_tech_keys_are_product_cards(self):
        def keys(name, text, pattern):
            body = re.search(r'^const ' + name + r' = \{\n(.*?)\n\};$', text, re.S | re.M)
            if body is None:
                raise AssertionError(f'no {name} object')
            return re.findall(pattern, body.group(1), re.M)
        tech = keys('TECH', self.template, r'^ ([a-z][\w-]*):"')
        self.assertGreater(len(tech), 50)
        for k in tech:
            self.assertIn(k, PRODUCT, f'TECH.{k}')
        for lang in ('fr', 'en'):
            text = (SRC / f'data.{lang}.js').read_text(encoding='utf-8')
            st = keys('ST', text, r'(?:^ |\}, ?)([a-z][\w-]*):\{')
            self.assertGreater(len(st), 50)
            for k in st:
                self.assertIn(k, PRODUCT, f'{lang}: ST.{k}')

    def test_every_role_row_is_neutral(self):
        # the rows share one neutral band; the colour stays on the cards' pills
        for lang in ('fr', 'en'):
            for fam, keys in rows(lang).items():
                for k in keys:
                    self.assertEqual(self.fr[k]['fam'], fam, k)
        # an inset line, not a border: a border would widen the band past the width --s counts on
        self.assertNotIn('const BAND', self.template)
        self.assertEqual(re.findall(r'\.dr\.band[^{]*\{[^}]*', self.template),
                         ['.dr.band{overflow-x:auto;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line)'])

    def test_every_pill_filters_a_block_of_its_family(self):
        # a pill shows its family alone: the rows of the agents and the guardrails, a grid for the others
        pills = json.loads(re.search(r'^const PILLS = (\[.*?\]);', self.template, re.M).group(1))
        self.assertEqual(sorted(pills), sorted(set(c['of'] for c in self.fr.values() if c['fam'] == 'family')))
        grids = re.findall(r'\$\{(\[[^\]]*\])\.map\(f=>grid\(f(?:,true)?\)\)', self.template)
        self.assertEqual(len(grids), 2)
        shown = {'agent', 'guard'} | {f for g in grids for f in json.loads(g)}
        self.assertEqual(shown, set(pills))
        self.assertIn('<div class="dr band" data-fam="${r.fam}">', self.template)
        self.assertIn('<div class="dr fam" id="d-${f}" data-fam="${f}">', self.template)
        self.assertIn('e.hidden = DKF ? e.dataset.fam!==DKF : e.hasAttribute("data-alone")', self.template)
        self.assertIn('.dkv [hidden]{display:none!important}', self.template)

    def test_later_cards_hide_on_demand(self):
        # shown by default; the filter hides the cards planned for later, and an arrow to nothing
        later = [k for k in PRODUCT if self.fr[k].get('next') == 'later' or k in re.findall(r'(\w+):\{next:"later"', (SRC / 'data.fr.js').read_text(encoding='utf-8'))]
        self.assertGreater(len(later), 5)
        self.assertIn('let DKF = "", DKL = false;', self.template)
        self.assertIn('${r.next==="later"?" later":""}', self.template)
        self.assertIn('.dkv[data-nolater] .tc.later{display:none}', self.template)
        # a row's cell of later cards keeps its room, and so do the arrows before and after it: the
        # other cells stay in their columns instead of one arrow stretching across the gap
        self.assertIn('.dkv[data-nolater] .cell.later,.dkv[data-nolater] .ar:has(+ .cell.later),.dkv[data-nolater] .cell.later + .ar{visibility:hidden}',
                      self.template)
        self.assertIn('.dkv[data-nolater] .cell.later .tc.later{display:grid}', self.template)
        self.assertNotRegex(self.template, r'\.cell\.later[^{]*\{display:none')

    def test_a_family_shown_alone_starts_at_the_top(self):
        # a filtered grid has no rows above it, so no top margin either
        self.assertIn('v.toggleAttribute("data-filtered", !!DKF);', self.template)
        self.assertIn('.dkv[data-filtered] .dsec{margin-top:0}', self.template)
        self.assertNotIn(':first-of-type', self.template)

    def test_every_role_row_fits_its_band(self):
        # A row is the role, a line, then its tools, report and instructions joined by two arrows. The width
        # of a card (--s) leaves out a band's gaps, its arrows and its line, so five cards fill it.
        self.assertIn('${cell([k])}<span class="sep" aria-hidden="true"></span>${chain([r.outils,[r.rapport],r.consignes])}</div>',
                      self.template)
        self.assertIn('.dr .sep{flex:none;width:1px;', self.template)
        size = re.search(r'--s:clamp\(\d+px,\(100cqw - (\d+)\*var\(--g\) - (\d+)\*var\(--a\) - (\d+)px\)/(\d+),', self.template)
        self.assertIsNotNone(size, 'the formula of --s')
        groups, links, cards_ = 4, 3, 5  # four groups of cards, a line and two arrows between them
        gaps = 2 + (groups + links - 1) + (cards_ - groups)  # the padding, between the items, inside the groups
        self.assertEqual([int(n) for n in size.groups()], [gaps, 2, 1, cards_])
        for lang, deck in (('fr', self.fr), ('en', self.en)):
            for k in sum(rows(lang).values(), []):
                self.assertTrue(deck[k]['outils'] and deck[k]['rapport'] and deck[k]['consignes'], f'{lang}: {k}')
                self.assertLessEqual(len(deck[k]['outils']) + len(deck[k]['consignes']), 3, f'{lang}: {k}')


if __name__ == '__main__':
    unittest.main()
