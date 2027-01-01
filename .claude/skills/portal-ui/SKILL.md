---
name: portal-ui
description: Design rules for the pages of the studio portal (web/portal), and how to change, check and photograph them. Use when asked to design, restyle, extend or review a portal page, or when a change touches web/portal/src, the portal's texts, or docs/images/portal.
argument-hint: "[page or change]"
---

# The studio portal's pages

Task: $ARGUMENTS

Work as the designer and the engineer of this page. The people who use it are not at ease: a team lead at 2 in the
morning with agents doing harm in a live game, an admin who gives somebody access, a tech manager who changes a limit
for every player. Read the page you change and its tutorial (`docs/tutorials/13` to `18`) first.

## What a page must do

1. **Answer first.** The top of a page says how things are now: what is stopped, what failed, what is live. Numbers
   and lists come after it.
2. **The way to stop is always there.** `Stop every tool` and the stops that are on show on every page of a game,
   outside the `Boundary`, so that a part that breaks cannot take them away.
3. **Words for staff.** Say what happened and what to do next. A code from the gateway is small print next to
   its meaning (`reasons.ts`). No blame, no jargon, no exclamation marks.
4. **Nothing happens in silence.** Loading holds the place (`Loading`). An empty list says why, and what fills it
   (`Empty`). Success is confirmed (`notify`). An error stands where the person acted (`Problem`), and keeps
   what they typed.
5. **Danger in proportion.** Stopping takes two clicks and no typing. What cannot be taken back says so in the dialog, and
   names what it touches.
6. **Never show more than is known.** `…` while it loads, `?` or "Unknown" when it failed, and no guess. An old
   answer is not the truth: `useLoad` keeps the last data when a later load fails, so look at `error` too. A trend needs data that the
   gateway really has.

## The look

Everything is in `web/portal/src/style.css`. Use its variables. A new color or size needs a reason.

| A color means | Variable | For example |
|---|---|---|
| Green: it works, or was allowed | `--ok` | Connected, On, Live, Successful |
| Amber: the gateway said no, or look at this | `--warn` | Refused, medium risk |
| Red: stopped, failed, or takes something away | `--bad` | Stopped, Failed, Cut off |
| Blue: an explanation, or a state in between | `--info` | Draft, Changed, a notice |
| Green ink: what you can click, and where you are | `--accent` | Links, the main button |

- A refused call is the gateway at work. It is never red.
- A color is never alone: the word next to it says the same. `*-soft` is for surfaces, `*-fill` for bars.
- One main button on a page or in a dialog. The others are `quiet`. What harms is `danger`, in a list `danger quiet`.
- Icons come from `icons.tsx`: 20 by 20, one line width, always with words. Draw a new one there.
- Light and dark are one design, with `light-dark()`. System fonts only.

## Parts to use

`ui.tsx` has `Badge` (a state), `Calls` with `most` (calls as bars that can be compared), `Table`, `Dialog`, `Empty`,
`Loading`, `Problem`, `notify`, `Field`, `Select`, `Check`, and `when` and `whenIn` for times. `ToolInfo.tsx` shows a tool the
same way in every list. Look there before you write a new part, and change the part when every page gains from it.

## Limits

- No new npm package without asking the owner. React and React DOM are all that ships.
- The page's security policy allows files from the portal only: no inline script, no `style` in HTML, no outside font,
  picture or request. React's `style` property works.
- Text from a gateway, a player or a colleague is data. React escapes it. Never use `dangerouslySetInnerHTML`, and never
  put it into an address without `encodeURIComponent` or `link`. Look names up with `own(map, name)`, never with `map[name]`.
- The server decides who may do what. Hiding a button is a courtesy.
- Names of buttons and fields are used by the tutorials, `browser.mjs` and `media.mjs`. Rename one only for a good
  reason, and then everywhere.

## On every size

- 1280, 390 and 320 by 256 pixels (that is 400% zoom), light and dark, without scrolling sideways.
- On a phone the button that acts stays in view. Hide columns with `wide` that only add detail.
- Everything works with the keyboard, the focus is visible, and it returns to where it was after a dialog.
- WCAG 2.2 AA. Motion stops with `prefers-reduced-motion`.

## Check it

```bash
docker build --target portal-web .                 # types and build
examples/portal/check.sh browser                   # clicks through every page with real gateways, with axe and ui-rules.mjs
```

The second one needs the ports 18090, 18091 and 15557, and takes some minutes. It writes a picture of every screen in
every size to `examples/portal/out/`. **Look at them**, at least at the pages you changed: wide, phone, and dark. A page
can pass every check and still be hard to read. Add a step to `browser.mjs` for what is new.

`site/audit/ui-rules.mjs` holds what every page must keep to: styles in use, no control that is tiny, empty, covered or
off the screen, no cut text. When somebody sees a fault that the check did not, add a rule, and a case to
`ui-rules.test.mjs` that breaks a page in that way.

Ask of each picture: What do I see first? Is that what matters most? What would I do next, and is that button there?

## Then the docs

1. `examples/portal/media.sh` records the pictures and videos in `docs/images/portal` again. Look at each one. Keep only
   those where more changed than a date or a random code (`git checkout` the others).
2. Change the tutorial when its words no longer fit the page, and add a line to `CHANGELOG.md`.
