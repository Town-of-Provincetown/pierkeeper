# The Logbook as one site log: build plan

- **Date**: December 23, 2026
- **Status**: Ready to build. This plan and mockup change no application code.
- **Branch**: `claude/logbook`, from `development` at `3e6a72a5`. All of this work stays on this one branch.
- **Mockup**: [`mockup.html`](mockup.html). Download it and open it in a browser. All names in it are made up.
- **Builds on**: [Logbook architecture](../../architecture/activity.md), the first [incident report design](../incident-report/README.md) and issue #63 (closed).

## Goal

Staff open the Logbook and see everything that happened at the harbor in one timeline. They write an entry in
a few seconds, tick entries to act on them, and turn entries into an incident report they can trust.

Most of this exists. Production already has staff entries with photos, links to records, incidents, filed
reports, custody and sharing between towns. This plan fixes three faults, rebuilds the Logbook page and tidies the incident page.
It uses only what PierKeeper already has, plus one small migration.

## Decisions already made

Do not reopen these without the maintainer.

- The Logbook is a site log of everything. It opens on all activity.
- It does not replace the group chat staff already use. No alerts, no read receipts.
- Admins only. Seasonal staff get access later.
- Routine events, such as sign-ins and email delivery, fold into one line.
- Entry type is optional. The types offered are Patrol, Assist, Enforcement, Maintenance and Customer. No Weather type.
- A checkbox is always visible under each staff entry's time. There is no "Select several" mode.
  Actions sit at the top right of the list and change with what is ticked.
- An incident has one narrative, at the top. Below it are the entries, headed "Associated logbook entries".
  There are no Findings, Actions taken, Outcome or Follow-up boxes.

## Step 1: Fix the server faults

Start here. A filed report can carry wrong information today. Each fix needs a test that fails first.

**1a. A correction must reach the incident.** `CorrectEntry` in `backend/internal/incidents/entries.go` creates a
new entry and marks the old one superseded. It does not carry over:

- the links in `incident_entries`, so the incident still lists the old text, and a new report would file it
- the photos and files, which stay on the old entry
- the map point, when the request sends no coordinates

Expected result: an open incident and its next filed version use the current entry, with all its files. The
original stays available as history. Files must still download, and selected files and custody records must still
point to the right file. Reports already filed must not change. Entries corrected before this fix must also come out right.
Finding the current entry and its files at read time would cover those without a data migration. Prefer that to moving evidence between records.

**1b. One log line per run of edits.** Every autosave in `UpdateIncident`
(`backend/internal/incidents/incidents.go`) writes an "updated incident" line to the activity feed. Show one line per
person, incident and run of edits. Keep every audit row. The live feed polls by recorded time, so check
that the approach works with it.

**1c. Only filing makes an incident Filed.** `UpdateIncident` accepts `status: "filed"`, and the page offers it in a menu.
Refuse that change on the server. `backend/internal/incidents/reports.go` already sets the status when a report is filed.

## Step 2: One timeline on the Logbook page

`web/src/activity/LogbookPage.tsx` stacks two lists, `StaffLogPanel` and `Logbook`, each with its own search.
Replace them with the single timeline in the mockup.

**Server**

- Feed rows for staff entries hold a summary cut at about 90 characters, with `entryId` in `detail`. Add the full entry to
  `ActivityItem` for those rows: note, type, place, subjects, files, incidents and correction state. Load entries in
  one query per page, not one per row.
- Show each entry once, in its current form. A correction or a detail edit must not add a second copy of it.
- Search must match the full note and the place, not only the summary. Keep the newest, oldest, live and count
  queries in `backend/queries/activity.sql` in agreement.
- Add `customer` to the entry types: the check in a new migration, `openapi.yaml`, `types.go` and `labels.ts`. Keep `observation`
  as the stored value for "no type" and keep `other` valid for old entries. Do not offer either as a choice.

**Page**

- The entry box is at the top and always open. The note comes first, then photo or camera, then optional type, time, place
  and links. Find people, vessels and moorings by typing, not with the long dropdowns in `LogEntryComposer.tsx`.
- One search box and one row of filters.
- Fold runs of routine (`minor`) events. A search or filter still finds them.
- One entry ticked: **Correct**, **Share**, **Add to incident**. Several ticked: **Share**, **Add to incident**. Ticks
  survive a search or filter. **Add to incident** offers existing incidents or a new one. **Share** copies text.
- Staff can edit the links on an entry. The server accepts this now, but "Edit details & links" shows only time and place.
- New entries from coworkers appear without a reload. While someone is scrolled down, hold them behind a "new entries" button.
- On a phone the first entries are near the top, and nothing scrolls sideways.

`Logbook` and `LogEntryComposer` also appear on record pages, and the incident pages reuse `EvidenceGallery`
from `StaffLogPanel.tsx`. Keep those working. Residents must never see feed or staff log content.

## Step 3: Tidy the incident page

In `web/src/incidents/IncidentDetailPage.tsx`:

- Put the narrative first, then "Associated logbook entries".
- Remove the four extra boxes. If an incident already has text in them, show it read-only under the narrative.
  Never delete it. Keep the database columns, and keep old filed reports displaying in full.
- Remove the status menu. Show Draft or Filed from the record. Existing Open and Closed incidents still display correctly.
- Choose people from PierKeeper records, or type a name when there is no record. The server already stores `UserID`.
- Add the responsible staff member. The server already stores it.
- List the vessels linked to the incident's entries, each linked to its vessel page.

## Not in this build

The mockup shows some of these. Leave them out, with no placeholder buttons:

- vehicles, and vessels added straight to an incident with a part or damage
- voiding and restoring an incident
- interview recordings and transcripts, PDF reports, citations and comments on entries

## How to work

1. Read the root `AGENTS.md` and the Town CI/CD standard it links. Both apply. PierKeeper is Alpha.
2. Work and commit only on `claude/logbook`. Do the steps in order, in small commits with `Refs #63`.
3. This repository is public. Use made-up names, vessels and events in code, tests, screenshots and commits.
4. Regenerate with `make generate`, `sqlc generate` and `make schema` as `AGENTS.md` says. Never edit generated files by hand.
5. Test on the branch **before** it reaches `development`. Run focused tests as you go, then full CI:
   `gh workflow run ci.yml --ref claude/logbook`. This is stricter than the current written rule and is what the maintainer wants.
6. When a step passes, merge the latest `development` into the branch, test again, and merge the branch to `development`.
   Never force-push. Then check the page on `dev.pierkeeper.com` at 1440 px and 390 px. If it asks for an access
   code, ask the maintainer.
7. Stop at `development`. People open and merge the pull requests to `staging` and `production`.
8. Update `docs/architecture/activity.md` in the same change as the behavior.

## Done means

- Correct an entry that is in a draft incident, then file. The report has the corrected note and the photo. An earlier
  filed version is unchanged.
- Ten autosaves in a row leave one line in the Logbook and ten audit rows.
- No request can set an incident to Filed except filing a report.
- A note longer than 90 characters shows in full, and a search for its last word finds it.
- A new entry with a photo takes one screen on a phone.
- Ticking one or several entries shows the right actions, and both ways of adding to an incident work.
- An incident with old Findings text still shows that text.
- Full CI passes on the branch, and coverage has not dropped.
