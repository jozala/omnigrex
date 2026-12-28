# The design system of the UI

[Contributor guide](README.md) · [Work on the UI](development.md#work-on-the-ui)

The design system keeps the pages of the UI alike and calm: colour marks what needs attention, and always together with words or an icon.
Its only source is the code in `ui/src/`, and [decision 0118](../decisions/0118-build-the-ui-from-a-design-system-on-shadcn.md) says why it is built on shadcn/ui.

It has three layers, and a page uses the highest one that fits.

## The theme

`ui/src/theme.css` holds the theme as variables of Tailwind: every colour with a value for light and one for dark, and the font.
The setting of the system chooses between light and dark.
Sizes, spacing, and corner radii are those of Tailwind.

A colour has the name of its meaning, and a component uses that name, such as `text-muted-foreground`.
The palette of Tailwind is switched off, so a class such as `text-blue-600` does nothing.

| Colour | Use it for |
| --- | --- |
| `background`, `foreground` | The page and its text |
| `muted-foreground` | Text of less weight |
| `card`, `sidebar` | The surface of a box or a button, and that of the navigation |
| `accent` | The surface of what a person points at or is on |
| `border`, `input` | Lines, and the border of a control |
| `primary`, `primary-foreground` | What does something, and the text on it |
| `ring` | The outline of what has the focus |
| `attention`, `success`, `destructive` | What needs a person, went well, or failed |
| `attention-surface`, `attention-border` | The surface of the panel that asks a person to act, and the lines around and in it |
| `overlay` | What covers the page behind a dialog |

Text needs a contrast of at least 4.5 to 1 in both modes.

The font is Inter, which Omnigrex serves itself because the Content Security Policy allows no other origin.
The build contains its Latin characters in all weights, and other characters have the font of the system.

## Basic components

`ui/src/components/ui/` holds components of shadcn/ui on Base UI, copied and changed for the theme.

| Component | Use it for |
| --- | --- |
| `Button` | A click that does something: `outline` with a border, `ghost` for an icon alone or for what matters less, or `primary` for the one usual action of a panel or a dialog, never for one of several that a person chooses from. `buttonVariants` gives a link the same look |
| `NativeSelect` | A choice of one from a list, with the list of the browser |
| `Sheet` | What slides in over the page, such as the menu on a phone |

`cn` in `ui/src/components/cn.ts` joins classes, and a later one takes the place of an earlier one for the same property.

## Components of Omnigrex

| Component | Use it for |
| --- | --- |
| `AppShell` | What every page has around its contents: the navigation with the count of the Work Items that wait, and the person |
| `Page` | The frame of every page but Home: the breadcrumb, the title, and the contents below. With `follows` it says when the contents do not update by themselves |
| `Title` | The title of a Work Item in a list or a table, which leads to its page |
| `StateMark`, `StateIcon` | The state of a Work Item: its icon and its name in the colour of what it means, or the icon alone where words beside it say the state |
| `OutcomeMark` | How a run of a Stage went or goes: `Mark` shows words with their icon, and `outcomeLook` tells the icon and the colour of an outcome |
| `StageStrip` | The latest steps of the work, with the current one marked: four, or two where it is narrow |
| `Disclosure` | Contents of which only the name, and maybe the beginning, are there until a person opens them, such as the report of a Stage |
| `Dialog` | A question or a form over the page, in the dialog of the browser, which keeps the focus and gives it back to what opened it, or to the element `#actions` when that is gone |
| `TextField` | A field for a text of several lines with its label. With a `name`, the focus and the selection follow it when it moves to another place on the page |
| `SelectField` | A choice of one from a list with its label above it, such as in a form |
| `Checkbox` | A choice of yes or no with its label beside it |
| `Decided` | What became of a write, which a screen reader says, too. It lies in `ui/src/` |
| `Notice` | What went wrong or needs a word in place of contents, with a button to try again. It lies in `ui/src/` |
| `ExternalLink` | Every link that leaves Omnigrex, with its icon and a description for who hears the page |

The name of an outcome decides its look, whoever declared it:

- `published`, `approved`, `passed`, and `merged` have the green check, because they say a success in any Workflow.
- `blocked` is amber, because it needs a person.
- Every other name is neutral, also `failed`, because a Workflow may want it: a Stage that checks new tests wants them to fail.

## Texts in Markdown

`Markdown` in `ui/src/Markdown.tsx` shows every text of a person or an agent, such as a description, a report, a message, or a plan.
Its elements come from the text and have no classes, so `ui/src/markdown.css` gives them their form, in one place for all texts.
The sizes there follow the text around it, and the colours are those of the theme.
Code and tables that are wider than the text scroll by themselves, and not the page.
`Words` shows only the words of such a text, for a preview or a reason in a sentence.

These are the only styles outside of the classes of Tailwind, except for the few that `theme.css` has for every page, such as the outline of what has the focus.
A stylesheet belongs into a cascade layer of `theme.css`, because rules without a layer win over every class.

## Add a component

Add one with its first use, and not before.

1. Look for it in [shadcn/ui](https://ui.shadcn.com/docs/components), in the variant on Base UI.
2. Copy its source into `ui/src/components/ui/`, keep only the parts and variants that a page uses, and take its colours from the theme.
   A component that knows terms of Omnigrex goes into `ui/src/components/` instead.
3. Make every control at least 44 pixels high for a finger, such as with `min-h-11 md:pointer-fine:min-h-9`.
   For a link in a line, `ui/src/components/links.ts` has classes that do it without moving what stands around the link.
   The width alone does not tell a phone, because one that is held sideways is as wide as `md`.
4. Leave a table its `display`, or give the table and each part of it its `role`, because some browsers take a table with another `display` for none.
5. Name the file and the revision under "Components of shadcn/ui" in [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md), and there also each new npm package.
6. Add a row to this page.
7. Run the [browser suites](testing.md#browser-suites-of-the-ui), which fail when a page breaks the Content Security Policy.

The policy blocks inline `<style>` elements.
`CSPProvider` in `ui/src/App.tsx` keeps Base UI from adding them, so a component that needs one has to have those styles as classes.
