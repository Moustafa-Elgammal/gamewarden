// What must hold on every page that we show, whatever is on it: the docs site (ui.mjs) and the studio portal
// (examples/portal/browser.mjs). axe finds what a screen reader would miss. These rules find what an eye would see
// at once: a style sheet that is gone, an empty or tiny button, something cut off, covered or off the screen.
// ui-rules.test.mjs breaks a page on purpose for each rule.

/** Returns what is wrong with the page as it is now, as sentences. ignore: a selector for parts that are not ours. */
export async function uiProblems(page, { ignore = '' } = {}) {
  return page.evaluate(async (ignore) => {
    const out = [];
    const say = (rule, list) => { if (list.length) out.push(`${rule}: ${[...new Set(list)].slice(0, 4).join(', ')}${list.length > 4 ? ` and ${list.length - 4} more` : ''}`); };
    const name = (e) => {
      const text = (e.getAttribute('aria-label') || e.getAttribute('title') || e.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 40);
      return `${e.tagName.toLowerCase()}${e.id ? '#' + e.id : ''}${typeof e.className === 'string' && e.className ? '.' + e.className.trim().split(/\s+/)[0] : ''}${text ? ` "${text}"` : ''}`;
    };
    // What is open on top of the page hides the rest of it on purpose.
    const modal = document.querySelector('dialog:modal') ?? document.querySelector('[popover]:popover-open');
    const root = modal ?? document.body;
    const mine = (e) => !ignore || !e.closest(ignore);
    // Hidden for the eye: not drawn, transparent, or shrunk to a point for screen readers.
    const seen = (e) => {
      if (!e.checkVisibility({ opacityProperty: true, visibilityProperty: true, contentVisibilityAuto: true })) return false;
      for (let n = e; n && n !== document.body; n = n.parentElement) {
        const s = getComputedStyle(n);
        const r = n.getBoundingClientRect();
        if (s.clipPath !== 'none' || s.clip !== 'auto' || (s.overflow !== 'visible' && (r.width <= 1 || r.height <= 1))) return false;
      }
      return true;
    };
    const all = (selector) => [...root.querySelectorAll(selector)].filter((e) => mine(e) && seen(e));
    const scrollsSideways = (e) => { // the part that an element can be scrolled in, so being outside is fine
      for (let n = e.parentElement; n && n !== document.body; n = n.parentElement) if (/auto|scroll/.test(getComputedStyle(n).overflowX) && n.scrollWidth > n.clientWidth + 1) return true;
      return false;
    };

    // 1. Every style sheet that the server sent with the page is in use. A script may have thrown one away.
    const html = new DOMParser().parseFromString(await (await fetch(location.href)).text(), 'text/html');
    const sent = [...html.querySelectorAll('link[rel~="stylesheet"][href]')].map((l) => new URL(l.getAttribute('href'), location.href).href);
    const used = new Set([...document.styleSheets].map((s) => s.href));
    say('a style sheet is not in use', sent.filter((h) => !used.has(h)).map((h) => h.split('/').pop()));

    const controls = all('button, a[href], input:not([type=hidden]), select, textarea, summary, [role=button], [role=tab]');
    const box = (e) => e.getBoundingClientRect();
    const inText = (e) => e.tagName === 'A' && getComputedStyle(e).display.startsWith('inline') && !/flex|grid/.test(getComputedStyle(e).display);

    // 2. A control is large enough to hit, and has something to see in it.
    say('a control is smaller than 24 by 24 pixels', controls.filter((e) => !inText(e) && !['checkbox', 'radio'].includes(e.type) && (box(e).width < 24 || box(e).height < 24)).map(name));
    const drawn = (e) => {
      if (e.matches('input, select, textarea')) return true;
      if ([...e.querySelectorAll('svg, img, video, canvas')].some((g) => seen(g) && box(g).width >= 8 && box(g).height >= 8)) return true;
      const walk = document.createTreeWalker(e, NodeFilter.SHOW_TEXT);
      while (walk.nextNode()) if (walk.currentNode.data.trim() && seen(walk.currentNode.parentElement)) return true;
      return [e, ...e.querySelectorAll('*')].some((n) => ['::before', '::after'].some((p) => {
        const s = getComputedStyle(n, p);
        return s.content !== 'none' && ((s.maskImage || s.webkitMaskImage || 'none') !== 'none' || s.backgroundImage !== 'none' || s.content.replace(/["']/g, '').trim() !== '');
      }));
    };
    say('a control shows nothing', controls.filter((e) => !drawn(e)).map(name));

    // 3. A control is on the screen, and nothing lies on top of it.
    const outside = (e) => box(e).right > innerWidth + 1 || box(e).left < -1;
    say('a control is off the screen', controls.filter((e) => outside(e) && !scrollsSideways(e)).map(name));
    const at = [document.scrollingElement, ...document.querySelectorAll('*')].filter((e) => e.scrollHeight > e.clientHeight || e.scrollWidth > e.clientWidth).map((e) => [e, e.scrollLeft, e.scrollTop]);
    const covered = [];
    for (const e of controls) {
      if (outside(e) || getComputedStyle(e).pointerEvents === 'none') continue;
      e.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' });
      const r = e.getClientRects()[0] ?? box(e);
      const x = r.left + r.width / 2;
      const y = r.top + r.height / 2;
      if (x < 0 || y < 0 || x >= innerWidth || y >= innerHeight) continue;
      const top = document.elementFromPoint(x, y);
      if (top && !e.contains(top) && !top.contains(e) && !(e.labels && [...e.labels].some((l) => l.contains(top)))) covered.push(`${name(e)} under ${name(top)}`);
    }
    for (const [e, left, top] of at) e.scrollTo({ left, top, behavior: 'instant' });
    say('a control is covered', covered);

    // 4. Text is not cut off. An ellipsis, and a part that scrolls, are on purpose.
    const cut = all('*').filter((e) => {
      if (![...e.childNodes].some((n) => n.nodeType === 3 && n.data.trim())) return false;
      const s = getComputedStyle(e);
      if (s.textOverflow === 'ellipsis' || s.webkitLineClamp !== 'none') return false;
      return (/hidden|clip/.test(s.overflowX) && e.scrollWidth > e.clientWidth + 2) || (/hidden|clip/.test(s.overflowY) && e.scrollHeight > e.clientHeight + 4);
    });
    say('text is cut off', cut.map(name));

    // 5. Pictures load and keep their shape. An icon without its style grows to the size of a picture.
    const pictures = all('img').filter((i) => i.complete);
    say('a picture does not load', pictures.filter((i) => !i.naturalWidth && !/\.svg($|\?)|^data:image\/svg/.test(i.currentSrc)).map((i) => i.getAttribute('src')));
    say('a picture is out of shape', pictures.filter((i) => i.naturalWidth && i.clientHeight > 8 && getComputedStyle(i).objectFit === 'fill'
      && Math.abs(i.clientWidth / i.clientHeight / (i.naturalWidth / i.naturalHeight) - 1) > 0.04).map((i) => i.getAttribute('src')));
    say('an icon is too large', all('button svg, a svg, summary svg, label svg').filter((g) => box(g).width > 64 || box(g).height > 64).map((g) => name(g.parentElement)));

    // 6. The page does not scroll sideways.
    const over = document.documentElement.scrollWidth - document.documentElement.clientWidth;
    if (over > 1) out.push(`the page scrolls sideways by ${over} pixels`);
    return out;
  }, ignore);
}
