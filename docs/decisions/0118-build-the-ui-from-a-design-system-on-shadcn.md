---
status: Accepted
date: 2026-12-27
decision-makers: [Mariusz]
---
# Build the UI from a design system on shadcn/ui

## Context
The UI has one stylesheet of its own and no shared components, so its pages repeat markup and look alike everywhere, and a person cannot see what matters.
Mariusz wants all of its pages redesigned, with easier development and little duplication.
The Content Security Policy of the UI allows only its own origin and no inline styles ([decision 0111](0111-serve-the-ui-behind-an-authentication-proxy.md)).

## Decision
The UI uses Tailwind and the components of shadcn/ui on Base UI, whose source is copied into `ui/`.
A light design system has three layers: a theme with light and dark values, the basic components that a page needs, and components of Omnigrex, such as the strip of Stages.
Its only source is the repository, and a drawing elsewhere is a reference for the look alone.
The style is calm: colour marks what needs attention, always together with words or an icon.
A component is added with its first use, and not before.

## Rationale
Plain CSS with own components needs no new packages, but dialogs, menus, and focus handling would be written and maintained here.
A packaged component library brings a look and an interface of its own, which are harder to change than copied source.
A design system in a design tool was rejected as the source, because it and the code would drift apart.
A second, more colourful style was drawn and not chosen: labels on every row compete for attention.

## Consequences
The build gains Tailwind, and the binary embeds more packages, which `THIRD_PARTY_NOTICES.md` has to name.
Improvements of shadcn/ui do not arrive by themselves, because the copied source belongs to Omnigrex.
Components must work under the policy; it is not loosened for them.

## Links
- [Plan of the redesign](../plans/2026-12-27-ui-redesign.md), RD-1, RD-2, and RD-6
