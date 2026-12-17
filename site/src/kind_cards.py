# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Which card of the deck is which kind of the API, from the specs.

A role's card is its role kind, TakeCare<Role>; the card of the report it
hands in is its record kind; two places and the Rope are linked by hand. The
sheet of a linked card turns over to its kind's YAML. A kind with no card of
its own is on no sheet, never with the picture of another card: it stays in
the Reference's fields.
"""
import json, pathlib, re

SRC = pathlib.Path(__file__).resolve().parent

# Spec 06 §3, table "Role | Record kind". kind_cards_test.py compares the two.
RECORD = {
    'doc': 'TakeCareInvestigation',
    'intendant': 'TakeCareSurvey',
    'kine': 'TakeCareReview',
    'mecano': 'TakeCareMaintenance',
    'coach': 'TakeCarePeakReview',
    'nutri': 'TakeCareCostReview',
    'guide': 'TakeCareConversation',
}

# The links no role gives.
BY_HAND = {
    'campdebase': 'TakeCarePlatform',  # spec 06 §11, "Le Camp de base"
    'terrain': 'TakeCareDemo',       # spec 06 §11, "Le Terrain d'entraînement": the demo mode is its first version
    'corde': 'TakeCareApprovedList',   # spec 18 §2: who may call the Guide through the Rope
}

# The kinds with no card of their own: only in the fields.
FIELDS_ONLY = {
    'TakeCareVerdict',        # a person's own action (ADR 0023)
    'TakeCareConnector',      # spec 06 §11: the Bag is "a view, not a kind"
    'TakeCareEquipmentList',  # spec 06 §11: the Base camp's card is TakeCarePlatform, named first
}


def cards(lang):
    """The CARDS object of data.<lang>.js: one card per line, JSON."""
    text = (SRC / f'data.{lang}.js').read_text(encoding='utf-8')
    body = re.search(r'^const CARDS = \{\n(.*?)\n\};$', text, re.S | re.M)
    if body is None:
        raise ValueError(f'data.{lang}.js: no CARDS object')
    return json.loads('{' + body.group(1) + '}')


def pairs(deck):
    """Every (card, kind) the rule gives, whether the kind has its CRD yet or not."""
    roles = [k for k, c in deck.items() if c['fam'] in ('agent', 'guard')]
    return ([(k, 'TakeCare' + k.capitalize()) for k in roles]
            + [(deck[k]['rapport'], RECORD[k]) for k in roles if k in RECORD]
            + list(BY_HAND.items()))


def link(deck, crds):
    """The cards whose sheet turns over to a kind, {card: kind}. A card with
    two kinds, a kind with two cards, or a CRD that is neither on a card nor
    fields-only, is an error, and so is a link by hand to a card the deck
    does not have."""
    unknown = sorted(set(BY_HAND) - set(deck))
    if unknown:
        raise ValueError(f'kind_cards.py: no card {", ".join(unknown)} in the deck for BY_HAND')
    given = pairs(deck)
    for what, i in (('card', 0), ('kind', 1)):
        names = [p[i] for p in given]
        twice = sorted({n for n in names if names.count(n) > 1})
        if twice:
            raise ValueError(f'kind_cards.py: more than one link for the {what} {", ".join(twice)}')
    shown = {card: kind for card, kind in given if kind in crds}
    both = sorted(FIELDS_ONLY & set(shown.values()))
    lost = sorted(set(crds) - set(shown.values()) - FIELDS_ONLY)
    stale = sorted(FIELDS_ONLY - set(crds))
    if both or lost or stale:
        raise ValueError('kind_cards.py:'
                         + (f' {", ".join(both)} has a card and is fields-only;' if both else '')
                         + (f' {", ".join(lost)} has no card and is not fields-only;' if lost else '')
                         + (f' no CRD for {", ".join(stale)};' if stale else ''))
    return shown
