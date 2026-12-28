# PierKeeper design brief

**Status:** Decisions confirmed Dec 7, 2026. No application code changed yet.
**Date:** Dec 5, 2026
**Owner:** Pete. **Reviewer:** Arel.
**Direction:** Tideline (Pete decided this on Dec 5, 2026).

This brief says where the design of PierKeeper goes. Read it before you start a new design
or a design brief in `docs/designs/<feature>/`.

- **This brief** sets the direction: who the app is for, the principles, and the visual
  language that new designs use.
- **`README.md` and `tokens.json` in this folder** say how the built app looks today. The code
  is the source of truth for a built page.
- **When the two differ:** a built page keeps its current look until a design brief for that
  page changes it. A new design follows this brief. Do not restyle the whole app in one change.

## 1. What PierKeeper is

PierKeeper is a tool between **Customers** and **Authorities**. A Customer uses it to find,
understand, apply for and pay for an Authority's services. A subscribed Authority uses it to
manage those services and to serve its Customers. PierKeeper is not a party to the contracts issued to Customers by Authorities.

- One account serves a Customer for every Authority, which is typically a municipality. The Customer never types the same facts twice because PierKeeper stores those facts centrally.
- The public chart shows every municipality, regardless of whether they are an active Authority on PierKeeper.
  A subscribed (also known as Active) town/municipality (same thing) transacts in PierKeeper. For other towns, PierKeeper shows the public
  facts and links out to whatever system the Town uses.
- Most Authorities are municipalities. A private marina can be an Authority. PierKeeper is
  open source software that the Town of Provincetown owns. It is not a company
  (`docs/architecture/ownership.md`).

The words come from the information architecture: `information-architecture.md` here.

## 2. Who uses it

| Who | Where they are | What they need |
|---|---|---|
| **Visitor** (non-logged-in user who views data) | A phone or a laptop, anywhere | Find an Authority, see their services, see what is open, see how to apply. |
| **Customer** (person with an account who interacts with Authorities; applicant, waitlisted Customer, or permit holder) | Often uses only a phone (mobile web or native app) to access PierKeeper. Can deal with all Authorities. | Apply, pay, renew, keep the vessel and the insurance current, answer the Authority. |
| **Admin** (control over an Authority) | The office, the dock and the boat | See what needs a decision, act on it with the history in view, configure the Authority, see reports. |
| **Superuser** (PierKeeper staff member) | The platform console | Help an Authority only with its grant. Every view is logged. |

**Persona zero** is the Admin of a working New England harbor. Every such Admin in New
England is the buyer.

**Words.** PierKeeper uses four role words: **Superuser** (PierKeeper staff member),
**Admin** (control over an Authority), **Customer** (person with an account who interacts
with Authorities), and **Visitor** (non-logged-in user who views data). Keep **Authority** for
a municipality or marina. Never write "member", "membership", or "Boater" as a role (`README.md`,
"Content fundamentals").

## 3. Principles

1. **Design quality is the product.** We win against the incumbents because the app looks
   and feels better. UI is part of the work, not a step at the end.
2. **Write in Simplified Technical English.** See `README.md`, "Content fundamentals".
3. **Accessible to WCAG 2.2 AA.** Check text contrast on glass over the busiest part of the
   chart, not over plain water. Respect reduced motion.
4. **The chart is home.** Everyone starts on one chart of the coast. A town that runs on
   PierKeeper and a town that is only listed show on the same chart, with different marks.
5. **Four depths over one chart.** Each screen is at one depth:
   - **Chart (depth 0):** the live chart. It pans and zooms. No glass.
   - **Place (depth 1):** a harbor, a field or a mooring, on clear glass. The chart stays live
     under it.
   - **Task (depth 2):** one job, such as "Request a mooring, step 2 of 3", on frosted glass.
     The chart stops moving.
   - **Desk (depth 3):** the Admin's work, such as "Needs you · 7". The chart is a still
     picture under the desk. It does not load while the person works. One click brings it back.
6. **One app, one record, many viewers.** All people see the same page for a record. The
   relationship of the viewer to the record, their permissions and the towns that share data
   decide what shows and which buttons appear. A viewer sees "Seen as …" when it helps. The
   URL still decides the area (resident or admin), as `information-architecture.md` says.
7. **One accent for primary actions and decisions.** Chart magenta (`#C8197C`) fills primary
   buttons and marks only what needs a person to act. Everything else is ink on paper.
8. **Shape first.** Color is never the only signal. Each state has a glyph shape, such as held,
   open, asked for, offered, in grace and lapses soon.
9. **History at the moment of action.** The correct history shows next to the action, without
   a search.
10. **Built for the dock.** Design for a phone on a moving boat first: large targets, one hand,
    short words. PierKeeper also plans native mobile apps for iOS and Android. Assume a live
    connection. Do not design offline sync.
11. **Help the public through problems.** When a Customer meets a problem, such as insurance or
    registration, the app says the exact problem, the exact fix, and offers to do it.
12. **Automation underneath, people decide.** The system does the checks and the reminders. A
    step with consequences, such as the next offer on a waitlist, waits for a person.

## 4. Visual language (Tideline)

This is the target. The built app does not use it yet (see "When the two differ" above).

### Color

| Name | Value | Use |
|---|---|---|
| Abyss | `#0D1B1E` | Ink: text and held marks |
| Chart magenta | `#C8197C` | Primary buttons and items that need a person to act. Hover `#A8146A`. |
| Slate | `#3F5157` | Second ink: labels and secondary text |
| Muted | `#5F7075` | Small notes. Not for text that a person must read to act. |
| Paper | `#FBFCFB` | Surfaces: cards and panels |
| Fog | `#EDF0EF` | The ground behind surfaces |
| Line | `#D9E0E0` | Hairlines |
| Shoal | `#D2E4EB` | Shallow water |
| Deep | `#F6F9F9` | Deep water |
| Land | `#E8EAE4` | The shore and the town |

As on a nautical chart, shallow water has a tint and deep water is almost white. Magenta
fills primary buttons and marks what needs a decision, as a chart marks lights and cautions.

Contrast, measured: white on magenta 5.4:1, magenta on paper 5.3:1, slate on paper 8.1:1,
muted on paper 5.0:1, abyss on shoal 13.5:1. Magenta text on shoal is 4.1:1: use it only for
large text there.

### Type

- **Geist** for all text. **Geist Mono** for places and identifiers, because they are the
  names that people say: "A-07", "SH-214".
- Body text is 13.5 px on 1.45 line height.
- Money and dates use tabular figures: "$3,165 · Oct 31".

### Materials

| Depth | Material | Values |
|---|---|---|
| 0 Chart | No glass | The chart is live. |
| 1 Place | Clear glass | White 66%, blur 26, saturation 1.7. The chart is live under it. |
| 2 Task | Frosted glass | Blur 10, veil 34%. The chart stops moving. |
| 3 Desk | Frozen | Blur 26, veil 70%. A still picture, not a map. |

### Marks on the chart

Runs on PierKeeper (a filled dot), listed harbor (a ring), selected (magenta with a halo),
open mooring (a green ring), taken mooring (a small filled dot).

## 5. The brand

- **PierKeeper's own look** is the Tideline palette and type above. It shows on the chart, the
  public page, sign-in and the platform console.
- **A town's brand is data, never code** (convention #10). In Tideline, the town's name and
  brand color identify the town. Chart magenta fills primary buttons in every town so one
  accent means one thing. This replaces the old rule where the brand color filled the
  primary button (`README.md`, "Color").
- **The mark.** The mark is the keeper: a dock cleat with a striped mooring ball above it. Together
  they show a person with open arms. Use the outlined Geist wordmark for PierKeeper and plain text for town names. See "Iconography" in
  `README.md`. The magenta ball is the one use of chart magenta that does not mark an action.

## 6. Not designed yet

- The full Desk for the Admin, beyond "Needs you" and the main surface in the Tideline
  canvas.
- The platform console in the Tideline look.
- The claim flow after "Start the claim", and how a town proves that the person works for it.
- The data behind "every harbor" and the estimates, such as counts from aerial photos.
- A base map that looks like a nautical chart. The app uses OpenStreetMap today.

## 7. Decisions (resolved Dec 7, 2026)

1. **Role words:** Use **Superuser** (PierKeeper staff member), **Admin** (control over an
   Authority), **Customer** (person with an account who interacts with Authorities), and
   **Visitor** (non-logged-in user who views data).
2. **Primary button color:** Yes. Chart magenta (`#C8197C`) replaces the town brand color as
   the fill of the primary button.
3. **PierKeeper mark:** Keep the current pin and waves for `#343` and `#345`. Design a
   wordmark later. (Replaced on Dec 23, 2026 by the keeper mark. See section 5.)
4. **Mobile apps:** Yes. Plan native mobile apps for iOS and Android alongside the web app.
5. **First page:** Move the public chart and town page first (after the scoped foundation
   and sign-in proof).


## Changes

- Dec 23, 2026: the keeper mark replaces the pin and waves. The name beside it stays plain.
- Dec 7, 2026: recorded decisions on terminology, magenta primary buttons, brand mark,
  native mobile apps, and rollout order.
- Dec 5, 2026: first draft, from Tideline, High Level, the product requirements and the
  information architecture.
