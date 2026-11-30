# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
"""The site's "What's new" page and Atom feed (RFC 4287), one per language,
built from docs/whats-new/<x.y.z>.md (English) and
site/src/whats-new/<x.y.z>.fr.md (French), final versions only
(docs/whats-new/README.md).

The text is rendered by a small Markdown subset: ## and ### headings,
paragraphs, "- " items, `code`, **bold** and [links](url) to http(s) or
relative addresses. Everything is escaped first; nothing else is HTML.
An entry's id is permanent (tag: URI, RFC 4151), whatever the site's
address: a feed reader never sees an entry twice.
"""
import html, pathlib, re
import xml.etree.ElementTree as ET

FIRST = (0, 6, 0)
ATOM = 'http://www.w3.org/2005/Atom'
TAG = 'tag:agaetis-it.github.io,2026:takecare-agents'
VERSION = re.compile(r'^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$')
TEXT = {
    'en': {'title': "TakeCare Agents · What's new", 'h1': "What's new", 'lead': 'What each version changes for you. The full list of changes is in the',
           'changelog': 'changelog', 'feed': 'Atom feed', 'back': '← TakeCare Agents', 'none': 'The first entry comes with version 0.6.0.',
           'date': '{d}'},
    'fr': {'title': 'TakeCare Agents · Nouveautés', 'h1': 'Nouveautés', 'lead': 'Ce que chaque version change pour vous. La liste complète des changements est dans le',
           'changelog': 'changelog', 'feed': 'flux Atom', 'back': '← TakeCare Agents', 'none': 'La première entrée arrive avec la version 0.6.0.',
           'date': '{d}'},
}
CHANGELOG = 'https://github.com/Agaetis-IT/takecare-agents/blob/main/CHANGELOG.md'


def vkey(v):
    return tuple(int(x) for x in v.split('.'))


def parse(path, version):
    """Returns (date, body) of a what's new file; exits on a file that does
    not hold its version and date (hack/whats-new-check.sh says more)."""
    text = pathlib.Path(path).read_text()
    m = re.match(r'---\n(.*?)\n---\n(.*)', text, re.S)
    if not m:
        raise SystemExit(f'{path}: no front matter (docs/whats-new/README.md)')
    meta = dict(re.findall(r'^(\w+): *(.*?) *$', m.group(1), re.M))
    if meta.get('version') != version or not re.fullmatch(r'\d{4}-\d{2}-\d{2}', meta.get('date', '')):
        raise SystemExit(f'{path}: the front matter needs version: {version} and date: YYYY-MM-DD')
    return meta['date'], m.group(2).strip()


def entries(root, lang):
    """The entries of a language, newest first: [(version, date, body)]."""
    d, pat = (root / 'docs' / 'whats-new', r'(.+)\.md') if lang == 'en' else (root / 'site' / 'src' / 'whats-new', r'(.+)\.fr\.md')
    out = []
    for f in sorted(d.glob('*.md')) if d.is_dir() else []:
        m = re.fullmatch(pat, f.name)
        if f.name == 'README.md' or not m or not VERSION.match(m.group(1)):
            continue
        out.append((m.group(1), *parse(f, m.group(1))))
    return sorted(out, key=lambda e: vkey(e[0]), reverse=True)


def inline(s):
    s = html.escape(s, quote=True)
    s = re.sub(r'`([^`]+)`', r'<code>\1</code>', s)
    s = re.sub(r'\*\*(.+?)\*\*', r'<b>\1</b>', s)

    def link(m):
        url = html.unescape(m.group(2))
        # http(s), or relative: no other scheme (javascript:, data:).
        if re.match(r'[a-zA-Z][a-zA-Z0-9+.-]*:', url) and not url.startswith(('http://', 'https://')):
            return m.group(1)
        return f'<a href="{html.escape(url, quote=True)}">{m.group(1)}</a>'
    return re.sub(r'\[([^\]]+)\]\(([^)\s]+)\)', link, s)


def render(md):
    """The Markdown subset, as HTML. ## becomes h3 and ### h4: the page's
    h2 is the version."""
    out, para, items = [], [], []

    def flush():
        if para:
            out.append('<p>' + inline(' '.join(para)) + '</p>'); para.clear()
        if items:
            out.append('<ul>' + ''.join(f'<li>{inline(i)}</li>' for i in items) + '</ul>'); items.clear()
    for line in md.splitlines():
        h = re.match(r'(#{2,3}) +(.*)', line)
        if h:
            flush(); n = len(h.group(1)) + 1; out.append(f'<h{n}>{inline(h.group(2))}</h{n}>')
        elif line.startswith('- '):
            if para: flush()
            items.append(line[2:].strip())
        elif not line.strip():
            flush()
        elif items and line.startswith('  '):
            items[-1] += ' ' + line.strip()
        else:
            if items: flush()
            para.append(line.strip())
    flush()
    return '\n'.join(out)


def page(lang, es, site, fonts, favicon):
    t = TEXT[lang]
    other = 'en' if lang == 'fr' else 'fr'
    body = '\n'.join(f'<article id="v{v}"><h2>{v} <small>{d}</small></h2>\n{render(b)}\n</article>' for v, d, b in es) or f'<p>{t["none"]}</p>'
    return f'''<!doctype html>
<html lang="{lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>{t["title"]}</title>
<link rel="canonical" href="{site}/{lang}/whats-new/">
<link rel="alternate" hreflang="fr" href="{site}/fr/whats-new/"><link rel="alternate" hreflang="en" href="{site}/en/whats-new/">
<link rel="alternate" type="application/atom+xml" title="{t["title"]}" href="{site}/{lang}/feed.xml">
<link rel="icon" href="{favicon}">
<style>
{fonts}:root{{--night:#131417;--panel:#1B1D21;--line:#2A2D33;--ink:#EDE9E5;--mute:#A39E97;--orange:#FC693A}}
body{{background:var(--night);color:var(--ink);font:400 16px/1.6 'Poppins',system-ui,sans-serif;margin:0}}
main{{max-width:760px;margin:0 auto;padding:2rem 1.2rem 4rem}}
a{{color:var(--orange)}} code{{font:400 .9em 'IBM Plex Mono',monospace;background:var(--panel);padding:.05rem .3rem;border-radius:4px}}
h1{{font:800 2.2rem/1.1 'Poppins',sans-serif;margin:.6rem 0}} .lead{{color:var(--mute)}}
nav{{display:flex;justify-content:space-between;font:500 .85rem 'IBM Plex Mono',monospace}} nav a{{text-decoration:none}}
article{{border-top:1px solid var(--line);margin-top:2rem;padding-top:1rem}} h2 small{{font:400 .8rem 'IBM Plex Mono',monospace;color:var(--mute);margin-left:.6rem}}
h3{{color:var(--orange);font:600 .8rem 'IBM Plex Mono',monospace;text-transform:uppercase;letter-spacing:.06em;margin:1.4rem 0 .4rem}}
</style>
</head>
<body>
<main>
<nav><a href="../">{t["back"]}</a><span><a href="../feed.xml">{t["feed"]}</a> · <a href="../../{other}/whats-new/" hreflang="{other}">{other.upper()}</a></span></nav>
<h1>{t["h1"]}</h1>
<p class="lead">{t["lead"]} <a href="{CHANGELOG}">{t["changelog"]}</a>.</p>
{body}
</main>
</body>
</html>
'''


def feed(lang, es, site, fallback_date):
    """The Atom feed of a language. Its updated is the newest entry's
    date, or fallback_date (the newest release's) with no entry."""
    ET.register_namespace('', ATOM)
    q = lambda n: f'{{{ATOM}}}{n}'
    f = ET.Element(q('feed'), {'{http://www.w3.org/XML/1998/namespace}lang': lang})
    ET.SubElement(f, q('id')).text = f'{TAG}/{lang}'
    ET.SubElement(f, q('title')).text = TEXT[lang]['title']
    ET.SubElement(f, q('updated')).text = f'{es[0][1] if es else fallback_date}T00:00:00Z'
    ET.SubElement(f, q('link'), {'rel': 'self', 'type': 'application/atom+xml', 'href': f'{site}/{lang}/feed.xml'})
    ET.SubElement(f, q('link'), {'rel': 'alternate', 'type': 'text/html', 'href': f'{site}/{lang}/whats-new/'})
    ET.SubElement(ET.SubElement(f, q('author')), q('name')).text = 'TakeCare Agents maintainers'
    for v, d, b in es:
        e = ET.SubElement(f, q('entry'))
        ET.SubElement(e, q('id')).text = f'{TAG}/{lang}/{v}'
        ET.SubElement(e, q('title')).text = f'TakeCare Agents {v}'
        ET.SubElement(e, q('updated')).text = f'{d}T00:00:00Z'
        ET.SubElement(e, q('link'), {'rel': 'alternate', 'type': 'text/html', 'href': f'{site}/{lang}/whats-new/#v{v}'})
        ET.SubElement(e, q('content'), {'type': 'html'}).text = render(b)
    return '<?xml version="1.0" encoding="utf-8"?>\n' + ET.tostring(f, encoding='unicode') + '\n'


def check_badge(root, version):
    """From FIRST on, the hero badge's final version has its what's new in
    both languages: a release cut that forgets it fails."""
    if not VERSION.match(version) or vkey(version) < FIRST:
        return
    for f in (root / 'docs' / 'whats-new' / f'{version}.md', root / 'site' / 'src' / 'whats-new' / f'{version}.fr.md'):
        if not f.is_file():
            raise SystemExit(f'the hero badge says v{version} but {f.relative_to(root)} is missing: write the what\'s new in the release cut (docs/release.md step 2)')


def build(root, out, site, fonts, favicon, fallback_date):
    """Writes /<lang>/whats-new/index.html and /<lang>/feed.xml."""
    for lang in ('fr', 'en'):
        es = entries(root, lang)
        (out / lang / 'whats-new').mkdir(parents=True, exist_ok=True)
        (out / lang / 'whats-new' / 'index.html').write_text(page(lang, es, site, fonts.replace('../assets/', '../../assets/'), favicon))
        (out / lang / 'feed.xml').write_text(feed(lang, es, site, fallback_date))
