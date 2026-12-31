# Design handoff

A design starts as a Claude Design canvas on claude.ai or as an interactive HTML mockup built with an agent. All designs and mockups that an issue builds live in this repository under `docs/designs/<feature>/` (`README.md`, `mockup.html`, and `screens/` at 1440 px and 390 px). That folder is the build copy, and every related GitHub issue names its `docs/designs/<feature>/` path.

Every design follows [Tideline](../design-system/README.md). Define shared controls and motion there. Feature folders demonstrate them.

Target `development` for design changes. Documentation-only changes do not deploy.

## The folder

```
docs/designs/<feature>/
  README.md                       the brief: read it first
  screens/                        one picture for each screen and each state
    <screen>-desktop.png          1440 px wide
    <screen>-phone.png            390 px wide
    <screen>-<state>-desktop.png  for example main-no-photo-desktop.png
  mockup.html                     optional: a standalone HTML mockup
```

`<feature>` is lowercase with hyphens, and it names the page or the feature, for example
`vessel-details`.

## screens/

The builder builds what it sees, so the pictures are the most important part of the folder.

- Make one picture of each artboard at 1440 px wide and one at 390 px wide.
- Make one more picture for each state that the issue builds: empty, error, long text,
  no permission. When a state has no picture, the builder invents it.
- Name each picture `<screen>-<state>-<desktop|phone>.png`. Leave out `<state>` for the
  normal state.
- Export the pictures from the editable source (Export, then PNG), or render `mockup.html` with
  Playwright.
- Keep each picture under about 500 KB. Compress it with `oxipng` or `pngquant`. Do not use
  Git LFS.
- List each picture in the README, with what it shows.

## README.md

Start with these lines:

- **Date:** the date of the latest export
- **Status:** for example "Draft for review", and whether application code changed
- **Input:** what the design was based on, such as a brief, a staging page or a
  requirements file
- **Design system:** `docs/design-system/`
- **Mockup / editable source:** `docs/designs/<feature>/mockup.html` or the editable source link

Then these sections:

1. **The screens:** a table with one row for each picture in `screens/`: the file, the
   artboard, the width, the state and what it shows.
2. **Main design decisions:** numbered, from the canvas's notes.
3. **Tweaks:** the levers that each artboard offers, such as a brand color or an empty state.
4. **Fits with:** how the design relates to the information architecture and the other
   briefs, with any differences.
5. **Not designed yet.**
6. **Data in the mockups:** what is sample data or made up.
7. **Changes:** one dated line for each export, with what changed and the canvas version.

`docs/designs/vessel-details/README.md` is an example.

## Change a design

- Update `mockup.html` or the editable source and export the pictures again. Overwrite the old copies.
- When a screen is removed, remove its files from `screens/`.
- Update **Date** and the sections that changed. Add a line under **Changes**.
- Record design changes on the related issue at any status. Update the description if it is out of date.

## After the build

- Record the merge date, issue number, and commit in the design README when the implementation reaches `development`.
- Follow the [issue workflow](lifecycle.md) for user confirmation. A merged design alone does not complete the feature.
- Record staging and production dates only after verifying those deployments.
- Code records what shipped. Keep the intended design in Tideline. Mark discrepancies, retire obsolete examples and link the replacement.

## Where a design lives

Tideline owns shared behavior, including the Console. A feature folder contains the page content and review examples. The current example linked from Tideline is the
one the build uses.
