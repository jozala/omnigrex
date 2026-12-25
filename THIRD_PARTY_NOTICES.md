# Third-party notices

Omnigrex's own license is in `LICENSE`.
This file records attribution for third-party material copied or adapted into the repository, and for the npm packages in the UI; it is not a complete inventory of package dependencies.
Preserve this file and the referenced license files when distributing the affected material.

## Matt Pocock's grilling skill

- Source: https://github.com/mattpocock/skills
- Revision: `4ae2317ddb22b046e26455e4f9c9b3aaaf62212d`
- Upstream file: `skills/productivity/grilling/SKILL.md`
- Source Git blob: `d2f09a18e6a6c65c55f1271ba08dfeaf06f0bed3`
- Source SHA-256: `a146842ed93ca43d833550fa9adf02e58cb63c83fea9d4b4522995b82242d4e2`
- Affected local file: `internal/agentinstructions/planner.md`, embedded in the Omnigrex binary.
- License: MIT; see [the original copyright and license notice](third-party/mattpocock-grilling/LICENSE).

The pinned source and root license were supplied in Work Item #164 through the scoped Issue read boundary.
The discovery procedure was adapted to bound rounds to five questions, replace sub-agent delegation with local investigation, retain routine-detail authority, and end at planning-only confirmation/revalidation.
The v2 procedure restores the upstream yes-accepts-recommendation requirement, uses ordinary-language examples, and adds Omnigrex short-reference, explicit-assessment and lightweight-checkpoint guidance.

## Packages in the Omnigrex UI

The build of the UI bundles these npm packages, whose exact versions `ui/package-lock.json` pins, and the Omnigrex binary embeds the result.
`@ungap/structured-clone` has the ISC license, and all others have the MIT license, both below.

- `react`, `react-dom`, and `scheduler`, from https://github.com/facebook/react: Copyright (c) Meta Platforms, Inc. and affiliates.
- `openapi-fetch` and `openapi-typescript-helpers`, from https://github.com/openapi-ts/openapi-typescript: Copyright (c) 2023 Drew Powers

The following ones render Markdown.
They are `react-markdown`, `remark-breaks`, and `remark-gfm`, with the packages that these depend on.

- `@types/debug`, `@types/estree`, `@types/estree-jsx`, `@types/hast`, `@types/mdast`, `@types/ms`, `@types/react`, and `@types/unist`: Copyright (c) Microsoft Corporation.
- `bail`, `ccount`, `character-entities`, `character-entities-html4`, `character-entities-legacy`, `character-reference-invalid`, `mdast-util-to-string`, `unified`, `unist-util-is`, `unist-util-position`, and `vfile`: Copyright (c) 2015 Titus Wormer <tituswormer@gmail.com>
- `comma-separated-tokens`, `hast-util-whitespace`, `is-alphabetical`, `is-alphanumerical`, `is-decimal`, `is-hexadecimal`, `space-separated-tokens`, `trough`, `unist-util-stringify-position`, and `zwitch`: Copyright (c) 2016 Titus Wormer <tituswormer@gmail.com>
- `csstype`: Copyright (c) 2017-2018 Fredrik Nicol
- `debug`: Copyright (c) 2014-2017 TJ Holowaychuk <tj@vision-media.ca> and Copyright (c) 2018-2021 Josh Junon
- `decode-named-character-reference`, `hast-util-to-jsx-runtime`, `markdown-table`, `mdast-util-find-and-replace`, `mdast-util-from-markdown`, `mdast-util-gfm`, `mdast-util-gfm-autolink-literal`, `mdast-util-gfm-footnote`, `mdast-util-gfm-strikethrough`, `mdast-util-gfm-table`, `mdast-util-gfm-task-list-item`, `mdast-util-mdx-jsx`, `mdast-util-to-hast`, `mdast-util-to-markdown`, `micromark`, `micromark-core-commonmark`, `micromark-extension-gfm-table`, `micromark-factory-destination`, `micromark-factory-label`, `micromark-factory-space`, `micromark-factory-title`, `micromark-factory-whitespace`, `micromark-util-character`, `micromark-util-chunked`, `micromark-util-classify-character`, `micromark-util-combine-extensions`, `micromark-util-decode-numeric-character-reference`, `micromark-util-decode-string`, `micromark-util-edit-map`, `micromark-util-encode`, `micromark-util-html-tag-name`, `micromark-util-normalize-identifier`, `micromark-util-resolve-all`, `micromark-util-sanitize-uri`, `micromark-util-subtokenize`, `micromark-util-symbol`, `micromark-util-types`, `remark-gfm`, `remark-rehype`, `unist-util-visit`, `unist-util-visit-parents`, and `vfile-message`: Copyright (c) Titus Wormer <tituswormer@gmail.com>
- `dequal`: Copyright (c) Luke Edwards <luke.edwards05@gmail.com> (lukeed.com)
- `devlop`: Copyright (c) 2023 Titus Wormer <tituswormer@gmail.com>
- `escape-string-regexp` and `is-plain-obj`: Copyright (c) Sindre Sorhus <sindresorhus@gmail.com> (https://sindresorhus.com)
- `estree-util-is-identifier-name`, `mdast-util-mdx-expression`, `mdast-util-mdxjs-esm`, `micromark-extension-gfm`, `micromark-extension-gfm-autolink-literal`, `micromark-extension-gfm-strikethrough`, `micromark-extension-gfm-tagfilter`, and `micromark-extension-gfm-task-list-item`: Copyright (c) 2020 Titus Wormer <tituswormer@gmail.com>
- `extend`: Copyright (c) 2014 Stefan Thomas
- `html-url-attributes`: Copyright (c) Titus Wormer
- `inline-style-parser`: Copyright (c) 2012 TJ Holowaychuk <tj@vision-media.ca>
- `longest-streak` and `trim-lines`: Copyright (c) 2015 Titus Wormer <tituswormer@gmail.com>
- `mdast-util-newline-to-break` and `remark-breaks`: Copyright (c) 2017 Titus Wormer <tituswormer@gmail.com>
- `mdast-util-phrasing`: Copyright (c) 2017 Titus Wormer <tituswormer@gmail.com> and Copyright (c) 2017 Victor Felder <victor@draft.li>
- `micromark-extension-gfm-footnote`: Copyright (c) 2021 Titus Wormer <tituswormer@gmail.com>
- `ms`: Copyright (c) 2020 Vercel, Inc.
- `parse-entities`, `property-information`, and `stringify-entities`: Copyright (c) Titus Wormer <tituswormer@gmail.com>
- `react-markdown`: Copyright (c) Espen Hovlandsdal
- `remark-parse` and `remark-stringify`: Copyright (c) 2014 Titus Wormer <tituswormer@gmail.com>
- `style-to-object`: Copyright (c) 2017 Menglin "Mark" Xu <mark@remarkablemark.org>
- `@ungap/structured-clone`: Copyright (c) 2021, Andrea Giammarchi, @WebReflection

The MIT license:

```text
Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

The ISC license:

```text
Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES WITH
REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY
AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY SPECIAL, DIRECT,
INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES WHATSOEVER RESULTING FROM
LOSS OF USE, DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE
OR OTHER TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE USE OR
PERFORMANCE OF THIS SOFTWARE.
```
