# From the Logbook to an incident report

- **Date** — December 15, 2026
- **Status** — Draft for review. This mockup changes no application code.
- **Input** — [Issue #63](https://github.com/Town-of-Provincetown/pierkeeper/issues/63) and the sample shift at mooring M-114.
- **Design system** — [Tideline](../../design-system/brief.md)
- **Mockup / editable source** — [`docs/designs/incident-report/mockup.html`](./mockup.html)

Open the HTML file in a browser. On GitHub, choose **Download raw file** first. The mockup works offline.

## The screens

| View | Desktop at 1440 px | Phone at 390 px | What to check |
| --- | --- | --- | --- |
| Logbook | [Desktop](screens/logbook-desktop.png) | [Phone](screens/logbook-phone.png) | Three observations relate to the panel. The assist stays in the daily log. |
| Log entry | [Desktop](screens/log-entry-desktop.png) | [Phone](screens/log-entry-phone.png) | Staff can add a sample photo without a note. |
| Draft report | [Desktop](screens/report-draft-desktop.png) | [Phone](screens/report-draft-phone.png) | The author edits the narrative above the selected entries. |
| Filed report | [Desktop](screens/report-filed-desktop.png) | [Phone](screens/report-filed-phone.png) | The report shows the author, version and timeline. |
| Logbook after filing | [Desktop](screens/logbook-linked-desktop.png) | [Phone](screens/logbook-linked-phone.png) | Only the three selected entries show the incident number. |

## Main design decisions

1. An entry can stand alone. Staff can identify the vessel later.
2. An incident links observations from different staff members. Each entry keeps its author and time.
3. The report separates what staff observed from what they concluded. The sample leaves the source of the panel unconfirmed.
4. Later entries leave the filed report unchanged.

## Tweaks

- Choose **Log entry** to add a note or sample photo. Select its row to include it.
- Choose **Start incident**. Edit the narrative or return to **Logbook** to change the selection.
- Choose **File report**. Return to the Logbook and add another entry. Choose **View filed report** to compare.
- Choose **Restart sample** to discard changes and restore the sample shift.

## Fits with

The [Logbook](../../architecture/activity.md) shows the original observations. The [Details page pattern](../details-pages/README.md) puts relevant history beside the task.
The [information architecture](../../design-system/information-architecture.md#happenings) separates events from evidence.

## Not designed yet

The sample covers one incident. Issue #63 also covers links to other incidents, full report fields, evidence handling, supplemental reports and sharing between towns.

## Data in the mockups

The people, vessel, observations, weather and report are fictional. Photo and document labels stand in for files.
The mockup keeps changes in the current tab. It sends no data to PierKeeper.

## Changes

- December 15, 2026 — Version 1. Exported the interactive sample and five views at each width.
