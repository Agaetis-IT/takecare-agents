# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""Tests of the site's pages: a menu of five sections, Contribute and What's
new in the footer, the Lexicon's old address landing on the Reference, and a
Reference of fields only, with a side menu naming every kind of config/crd and
every chart.

    python3 -m unittest discover -s site/src -p '*_test.py'
"""
import pathlib, re, unittest

import build, gen_ref

SRC = pathlib.Path(__file__).resolve().parent
ROOT = SRC.parent.parent

MENU = [('deck', 'Le deck', 'The deck'), ('regles', 'Les règles', 'The rules'), ('architecture', 'Architecture', 'Architecture'),
        ('demarrer', 'Getting started', 'Getting started'), ('reference', 'Référence', 'Reference')]
FOOT = [('#contribuer', 'Contribuer', 'Contribute'), ('__WHATSNEW__', 'Nouveautés', "What's new"), ('#mentions', 'Mentions légales', 'Legal notice')]


def block(text, start, end):
    i = text.index(start)
    return text[i:text.index(end, i)]


def function(text, name):
    """The source of a top-level function of the template's script."""
    m = re.search(r'^function ' + name + r'\([^)]*\)\{\n.*?^\}$', text, re.S | re.M)
    if m is None:
        raise AssertionError(f'no function {name}')
    return m.group(0)


class Pages(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.fr = (SRC / 'template.html').read_text(encoding='utf-8')
        cls.en = build.english(cls.fr)
        cls.ref = gen_ref.reference(str(ROOT))

    def test_the_menu_has_five_sections(self):
        for lang, tpl in (('fr', self.fr), ('en', self.en)):
            nav = block(tpl, '<nav class="nav"', '</nav>')
            want = [(r, fr if lang == 'fr' else en) for r, fr, en in MENU]
            self.assertEqual(re.findall(r'<a href="#[a-z]+" data-r="([a-z]+)">([^<]+)</a>', nav), want, lang)
            self.assertEqual(re.findall(r'href="#([a-z]+)"', nav), [r for r, _, _ in MENU], lang)
            # GitHub and the other language stay in the header, nothing else
            self.assertEqual(len(re.findall(r'<a ', nav)), len(MENU) + 2, lang)
            self.assertIn('class="gh" href="https://github.com/Agaetis-IT/takecare-agents"', nav)
            self.assertIn('<a class="lang" id="lang" href="__OTHERLANG__"', nav)

    def test_contribute_and_whats_new_are_in_the_footer(self):
        for lang, tpl in (('fr', self.fr), ('en', self.en)):
            foot = block(tpl, '<footer class="foot">', '</footer>')
            want = [(h, fr if lang == 'fr' else en) for h, fr, en in FOOT]
            self.assertEqual(re.findall(r'<a href="([^"]+)"(?: data-r="[a-z]+")?>([^<]+)</a>', block(foot, '<nav class="fnav"', '</nav>')), want, lang)
            self.assertNotIn('#contribuer', block(tpl, '<nav class="nav"', '</nav>'))
        # the footer shows on every page, the home page included, and takes the current page's mark
        self.assertNotIn('is-home', self.fr)
        self.assertIn('document.querySelectorAll(".nav a[data-r],.fnav a[data-r]")', self.fr)

    def test_the_footer_says_logos_and_names_belong_to_their_owners(self):
        line = {'fr': "Les logos et noms cités appartiennent à leurs propriétaires ; leur usage n'implique aucun soutien de leur part.",
                'en': 'Logos and names shown belong to their owners; their use implies no endorsement.'}
        for lang, tpl in (('fr', self.fr), ('en', self.en)):
            foot = block(tpl, '<footer class="foot">', '</footer>')
            self.assertIn(f'<div class="tm">{line[lang]}</div>', foot, lang)
            self.assertNotIn(line['en' if lang == 'fr' else 'fr'], tpl, lang)
        # the footer's own small print, on a line of its own
        self.assertIn('.foot .tm{flex-basis:100%}', self.fr)

    def test_the_lexicon_lands_on_the_reference(self):
        self.assertIn('if(h==="lexique"){ h = "reference"; history.replaceState(null,"","#"+h); }', self.fr)
        routes = re.search(r'html = \(\{([^}]*)\}\[h\]\|\|home\)\(\);', self.fr).group(1)
        self.assertEqual(routes, 'deck, regles, architecture:archi, demarrer, reference, contribuer:contrib, mentions')
        self.assertNotIn('function lexique', self.fr)
        # no page links to the Lexicon any more
        for f in [SRC / 'template.html', SRC / 'data.fr.js', SRC / 'data.en.js', SRC / 'i18n_en.py', *sorted((SRC / 'whats-new').glob('*.md')),
                  *sorted((ROOT / 'docs' / 'whats-new').glob('*.md'))]:
            self.assertNotIn('#lexique', f.read_text(encoding='utf-8').replace('"lexique"', ''), f.name)
        self.assertNotIn('#lexique', self.en)

    def test_the_reference_has_no_card(self):
        page = function(self.fr, 'reference')
        for gone in ('flipCard', 'class="flips"', 'PLANNED', 'class="tc"', 'img('):
            self.assertNotIn(gone, page)
        self.assertNotIn('PLANNED', self.fr)
        self.assertIn('${refFields()}${refValues()}', page)
        # the card sheets keep their flip
        self.assertIn('flipCard(kd)', function(self.fr, 'carte'))

    def test_the_side_menu_names_every_kind_and_every_chart(self):
        page = function(self.fr, 'reference')
        self.assertIn('<nav class="rside" aria-label="La référence">', page)
        self.assertIn('${Object.keys(REF.kinds).map(k=>item("champs-"+k,', page)
        self.assertIn('${CHARTS.map(c=>item("valeurs-"+c,', page)
        # REF.kinds is config/crd, and CHARTS the charts whose values the Reference reads (build.check_charts)
        crds = {gen_ref.yaml.safe_load(f.read_text())['spec']['names']['kind'] for f in (ROOT / 'config' / 'crd').glob('*.yaml')}
        self.assertGreater(len(crds), 15)
        self.assertEqual(set(self.ref['kinds']), crds)
        build.check_charts(self.fr, self.ref['values'])
        for bad in ('const CHARTS = ["takecare"];', 'const CHARTS = ["takecare","takecare-crds","takecare-cluster"];'):
            with self.assertRaises(SystemExit):
                build.check_charts(self.fr.replace('const CHARTS = ["takecare","takecare-crds"];', bad), self.ref['values'])
        # each entry opens its kind or its chart
        self.assertIn('else if(h.startsWith("champs-") && REF.kinds[h.slice(7)]){ REFK = h.slice(7); html = reference();', self.fr)
        self.assertIn('else if(h.startsWith("valeurs-") && CHARTS.includes(h.slice(8))){ REFC = h.slice(8); html = reference();', self.fr)

    def test_the_values_fold_by_group(self):
        # a group's values show when its button opens it, or when the filter matches in it
        self.assertIn('<button type="button" aria-expanded="${VOPEN.has(t)}" data-vg="${esc(t)}">', self.fr)
        self.assertIn('tr.hidden = q ? !tr.dataset.q.includes(q) : !VOPEN.has(tr.dataset.g)', self.fr)
        self.assertIn('bindRefTabs(); bindVals();', self.fr)
        self.assertIn('innerHTML=valueRows(); bindVals();', self.fr)
        # a required value stays visible in its folded group's count
        self.assertIn('${nreq[t]?` · ${nreq[t]} requis en prod`:""}', self.fr)
        self.assertIn('${nreq[t]?` · ${nreq[t]} required in prod`:""}', self.en)

    def test_every_reference_entry_has_its_yaml(self):
        # each kind's tab shows its YAML example: an entry without one fails the build
        shown = {}
        build.check_kinds(self.fr, self.ref['kinds'], shown)
        no_yaml = re.sub(r'(\{kind:"TakeCareVerdict".*?), yaml:`', r'\1, example:`', self.fr, count=1)
        self.assertNotEqual(no_yaml, self.fr)
        with self.assertRaisesRegex(SystemExit, 'TakeCareVerdict, which the Reference shows'):
            build.check_kinds(no_yaml, self.ref['kinds'], shown)

    def test_under_the_hood_boxes_fold(self):
        # versions, specs and ADRs of the rules go to a folded box; the main text says what the product does
        for lang, page in (('fr', self.fr), ('en', self.en)):
            for k in ('ranger', 'psy', 'pisteur'):
                rule = re.search(r'^ ' + k + r':"([^"]*)"', block(page, 'const RULE = {', '\n};'), re.M).group(1)
                self.assertNotRegex(rule, r'\b(?:[Ss]pec \d+|ADR \d+|0\.\d+|1\.0)\b', f'{lang} {k}')
        self.assertEqual(self.fr.count('<summary>Sous le capot</summary>'), 2)
        self.assertEqual(self.en.count('<summary>Under the hood</summary>'), 2)
        self.assertIn('<details class="uh gfar"><summary>Going further</summary>', self.en)

    def test_the_architecture_shows_the_under_the_hood_diagram(self):
        fr, en = function(self.fr, 'archi'), function(self.en, 'archi')
        fig = block(fr, '<figure class="tc-capot"', '</figure>')
        # the figure, in French and in English
        self.assertIn('<figure class="tc-capot" aria-label="Sous le capot : l\'architecture de TakeCare Agents">', fr)
        self.assertIn('<figure class="tc-capot" aria-label="Under the hood: the architecture of TakeCare Agents">', en)
        for said in ('<span class="lbl">Your infrastructure</span>', '<span class="lbl">The gateway</span>', '<span class="lbl">Your tools, over MCP</span>',
                     '[["Inventory",[', '<span class="lbl">The Talkie, on your machine</span>', 'kagent, OpenTelemetry: CNCF.',
                     '<p><b>agentgateway</b>, the single control point: every call goes through it, and the Ranger sets its Markers there</p>'):
            self.assertIn(said, en)
        # no French left in the English figure (the card names come from data.en.js); a paragraph may open on a bold name
        for french in re.findall(r'<(?:span class="lbl"|small|p(?: class="[a-z-]+")?)>((?:<b>[^<]*</b>)?[^<$]+)<', fig) + re.findall(r'\["([^"]+)",\[\[', fig):
            if french not in ('traces', 'Documentation', 'Tickets', 'Versions'):
                self.assertNotIn(french, block(en, '<figure class="tc-capot"', '</figure>'), french)
        # at least 980 px wide, scrolling sideways inside its own box only
        self.assertIn('.tc-capot .cap-scroll{overflow-x:auto;', self.fr)
        self.assertIn('.tc-capot .cap{min-width:980px;', self.fr)
        # light and dark
        self.assertIn('@media (prefers-color-scheme: dark){:root:not([data-theme="light"]) .tc-capot{', self.fr)
        # every badge of img/pt is perched on the figure, and every logo and avatar it names exists
        img = SRC.parent / 'assets' / 'img'
        for f in sorted((img / 'pt').glob('*.webp')):
            self.assertIn(f'"{f.stem}"', fig, f.name)
        self.assertEqual(len(list((img / 'pt').glob('*.webp'))), 20)
        logos = re.findall(r'\["([a-z]+)","[^"]+"\]', fig) + re.findall(r'tile\("[^"]*","([a-z]+)"', fig) + ['kubernetes', 'aws', 'azure', 'gcp', 'vsphere']
        self.assertIn('opencost', logos)
        self.assertIn('trivy', logos)
        for n in logos:
            self.assertTrue((img / 'lg' / f'{n}.webp').is_file(), n)
        for k in re.findall(r'pk\("([a-z]+)"\)', fig) + ['coach', 'nutri', 'guide', 'doc', 'kine', 'mecano']:
            self.assertTrue((img / f'av-{k}.webp').is_file(), k)
        # the old diagram, its legend and their CSS are gone
        for gone in ('class="dgw"', '<svg class="dg"', '.dgw{', '.dg ', 'class="legend"', '.legend{', 'class="dot', '.dot{', 'DÉCLENCHEURS', 'TRIGGERS'):
            self.assertNotIn(gone, self.fr, gone)
            self.assertNotIn(gone, self.en, gone)


if __name__ == '__main__':
    unittest.main()
