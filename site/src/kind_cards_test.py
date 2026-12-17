# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Tests of the link between the deck's cards and the kinds of the API: it
follows the tables of spec 06, each card carries one kind at most, and every
CRD is on its card or in the fields.

    python3 -m unittest discover -s site/src -p '*_test.py'
"""
import pathlib, re, unittest

import build, gen_ref, kind_cards

ROOT = pathlib.Path(__file__).resolve().parent.parent.parent
KEYS = {'Kiné': 'kine', 'Mécano': 'mecano'}


def spec_table(header, role_col, kind_col):
    """{role key: kind} of the spec 06 table that starts with header."""
    spec = next((ROOT / 'docs' / 'specs').glob('06-*.md')).read_text(encoding='utf-8')
    out = {}
    for line in spec[spec.index(header):].splitlines()[2:]:
        if not line.startswith('|'):
            break
        col = [c.strip() for c in line.strip('|').split('|')]
        kind = re.match(r'`(TakeCare\w+)`', col[kind_col])
        if kind:
            out[KEYS.get(col[role_col], col[role_col].lower())] = kind.group(1)
    return out


class KindCards(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.deck = kind_cards.cards('fr')
        cls.crds = gen_ref.kinds(str(ROOT))
        cls.shown = kind_cards.link(cls.deck, cls.crds)
        cls.template =(kind_cards.SRC / 'template.html').read_text(encoding='utf-8')

    def test_links_follow_the_specs(self):
        record = spec_table('| Role | Record kind |', 0, 1)
        role = spec_table('| # | Role | Nature |', 1, 4)
        self.assertEqual(kind_cards.RECORD, record)
        self.assertEqual(len(role), 10)
        want = {**role, **{self.deck[k]['rapport']: kind for k, kind in record.items()},
                'campdebase': 'TakeCarePlatform', 'terrain': 'TakeCareDemo', 'corde': 'TakeCareApprovedList'}
        self.assertEqual(dict(kind_cards.pairs(self.deck)), want)
        self.assertEqual(self.shown, {card: kind for card, kind in want.items() if kind in self.crds})

    def test_one_kind_per_card_and_one_card_per_kind(self):
        for hand in ({'doc': 'TakeCareVerdict'}, {'journal': 'TakeCareDoc'}):
            old = dict(kind_cards.BY_HAND)
            try:
                kind_cards.BY_HAND.update(hand)
                with self.assertRaisesRegex(ValueError, 'more than one link'):
                    kind_cards.link(self.deck, self.crds)
            finally:
                kind_cards.BY_HAND.clear()
                kind_cards.BY_HAND.update(old)

    def test_a_link_by_hand_names_a_card_of_the_deck(self):
        old = dict(kind_cards.BY_HAND)
        try:
            kind_cards.BY_HAND['camp-de-base'] = kind_cards.BY_HAND.pop('campdebase')
            with self.assertRaisesRegex(ValueError, 'no card camp-de-base in the deck'):
                kind_cards.link(self.deck, self.crds)
        finally:
            kind_cards.BY_HAND.clear()
            kind_cards.BY_HAND.update(old)

    def test_every_crd_is_on_a_card_or_fields_only(self):
        self.assertEqual(set(self.shown.values()) | kind_cards.FIELDS_ONLY, set(self.crds))
        self.assertFalse(set(self.shown.values()) & kind_cards.FIELDS_ONLY)
        with self.assertRaisesRegex(ValueError, 'TakeCareNew has no card'):
            kind_cards.link(self.deck, {**self.crds, 'TakeCareNew': {}})
        with self.assertRaisesRegex(ValueError, 'no CRD for TakeCareVerdict'):
            kind_cards.link(self.deck, {k: v for k, v in self.crds.items() if k != 'TakeCareVerdict'})

    def test_sheets_take_the_link(self):
        # the sheet turns over to the kind the rule gives, with the YAML of KINDS
        build.check_kinds(self.template, self.crds, self.shown)
        self.assertIn('const KBYCARD = Object.fromEntries(Object.entries(REF.cards).map(', self.template)
        self.assertIn('<div class="big">${kd?flipCard(kd)', self.template)

    def test_a_sheets_flip_keeps_its_name_and_hides_its_back(self):
        # the front says the card's name and job; the back's Copy and Fields leave the Tab order until it is turned
        flip = re.search(r'^const flipCard = .*?</div>`;$', self.template, re.S | re.M).group(0)
        self.assertIn('alt="Carte : ${esc(byK[x.card].nick)}, ${esc(byK[x.card].job)}"', flip)
        self.assertNotIn('alt=""', flip)
        self.assertIn('<span class="face back" inert>', flip)
        self.assertIn('b.setAttribute("aria-pressed", on); b.querySelector(".back").inert = !on;', self.template)

    def test_reference_check_bites(self):
        # an entry without its CRD, a CRD without its entry, a sheet's kind without its YAML
        crds = dict(self.crds)
        for bad_crds, bad_shown in (
                ({k: v for k, v in crds.items() if k != 'TakeCareDoc'}, self.shown),
                ({**crds, 'TakeCareNew': {}}, self.shown),
                (crds, {**self.shown, 'trace': 'TakeCareNoYaml'})):
            with self.assertRaises(SystemExit):
                build.check_kinds(self.template, bad_crds, bad_shown)


if __name__ == '__main__':
    unittest.main()
