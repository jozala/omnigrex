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
All of them have the MIT license below.

- `react`, `react-dom`, and `scheduler`, from https://github.com/facebook/react: Copyright (c) Meta Platforms, Inc. and affiliates.
- `openapi-fetch` and `openapi-typescript-helpers`, from https://github.com/openapi-ts/openapi-typescript: Copyright (c) 2023 Drew Powers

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
