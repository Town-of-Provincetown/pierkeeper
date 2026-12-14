# Vessel Detail Page (harbormaster view): design draft 1

**Date:** Oct 26, 2026
**Status:** Layout confirmed on October 26, 2026. The implementation decisions below qualify the original mockups.
**Input:** the staging admin vessel page (`/admin/vessels/<id>` on provincetown.staging.harbormaster.boats). The mockup keeps the staging admin bar and side menu.
**Design system:** `docs/design-system/`.
**Also in:** the shared drive brief `designs/vessel-details-page/`, listed on the "hmdb designs" hub.

## Implementation decisions (#135)

Checked against staging `7ae7774`. These decisions take precedence over sample buttons, people and claims in the canvas.
The canvas remains a record of the original proposal. The implementation must use authorized, current records.
Work on `vessel-details`. Target pull requests at `staging`. Keep the issues open until production deployment.

### Layout and owner view

The user confirmed facts on the left and the Logbook on the right.
Use one `VesselPage` for staff and owners, with a full-width header above both columns.
At 390 px, put facts before history. Allow long names, addresses and identifiers to wrap.
The details page pattern permits this vessel-specific ordering. It does not change the proposed mooring page.
Do not create a second page shell or duplicate the owner and staff layouts.

Both modes show vessel facts, the linked insurance and authorized photos and messages.
The owner sees read-only facts initially. **Edit vessel details** opens the existing `VesselForm` in place.
Save returns to facts and updates the header. Cancel discards the draft and returns to the saved facts.
Keep the owner's profile-photo controls and confirmed removal action.
The owner never receives the admin activity feed, staff-only contacts or private municipality photos.
Until #142 combines history, retain the conversation, gallery and staff Logbook in the history column.
Do not label these separate stores as an already unified history.

### Edit actions and people

| Action | Owner | Staff |
| --- | --- | --- |
| Vessel details | Open the existing `account/VesselForm` in place. | Show facts and explain that the owner manages this global record. There is no staff update route. |
| Person details | Link to `/account/profile` for the existing profile form. | Link to `/admin/users/:ownerMemberId` only when that accessible membership exists. Its existing Edit profile action edits municipal profile fields. |
| Insurance | Link to `/account/insurance` for existing policy management. Use `VesselForm` to choose the linked policy. | Show the existing authorized policy and certificate. Explain that the owner manages the policy. Do not display a nonfunctional Edit button. |

Do not present municipal profile editing as permission to change the owner's global identity or email.
Use existing navigation when opening profile and insurance pages; browser Back returns to the vessel.
Reload saved facts when the vessel page mounts again. Preserve an unsaved vessel draft when another panel refreshes.

Person Details can show the owner and the linked policy's insurance agent.
Use the owner's actual membership for a person link, never the global identity ID.
Only show phone and address values from authorized profile data. Do not guess profile fields by their display labels.
The agent is policy contact information, labeled **Insurance agent · from the linked policy**.
An agent name alone does not identify a person account and must not create a person link.
Do not convert application free text into an operator, emergency contact or account.
Linked emergency contacts and authorized people remain under #69. A vessel-operator relationship remains a separate model decision.
For unknown ownership, say **Owner unknown**, omit person links, and keep municipality photos private.
For a known owner without a membership here, show only authorized contact values and explain the unavailable message action.

### Header summaries and location

Show make, model, year, registration and hull ID only when their values exist.
Use configured field labels and units; retain a readable fallback for stored fields whose schema is unavailable.
Keep slots for the owner's contact, permit summary, insurance summary and location preview.
Do not put loading failures into a **No permits** or **No policy** state.

For #138, use current permit records and term dates to find active permits.
Never infer status or payment from a timeline sentence or a registration field.
With one active permit, show its type, number and state. With several, show **N active permits** and list every permit below.
With no active permits, say **No active permits**. Historical permits and applications remain in the Permits block.
Show their actual lifecycle state, dates and invoice balance. An application without an invoice has no invented **Paid** badge.
Sort active permits first, then other records by their creation date, newest first, with IDs as stable tie-breakers.

Show a preview only when the active permits identify one distinct current location.
Deduplicate repeated references to the same mooring or inventory unit.
For several locations, show **N permitted locations** with explicit location links in the Permits block.
Do not silently choose the newest permit's location. Omit the preview when no supported location exists.
Open the existing harbor map focused on the selected authorized feature.
Keep the map's attribution, base-map control and keyboard-accessible Open map link.
The permitted location never becomes an authoritative Location field on the vessel.

The vessel currently links one insurance policy. Ignore other policies in the owner's account for its header status.
For a linked policy, show **Policy expires {date}**, **Policy expired {date}**, or **Policy expiry not recorded**.
This describes the recorded policy, without claiming verified coverage or satisfying a permit's insurance requirements.
For a future effective date, show **Policy starts {date}**. With no linked policy, show **No policy linked**.
An expiry date equal to today remains current through that date, using the existing date-only policy convention.
Multiple-policy selection and coverage aggregation require separate requirements; do not choose an arbitrary policy.

### Photo viewer and uploads

The background Logbook attachment refinement is specified in [Background attachments](background-photo-uploads.md).

Extract the viewer and actions from `VesselPhotos` for #141.
A thumbnail or existing header photo opens the same viewer, using the viewer's authorized image route.
Show source, caption, date and sharing state. Keep the full image and original file unchanged.
The owner can caption or delete their own photos, and choose any visible photo as the profile photo.
Staff can caption, delete and change sharing only for this municipality's photos. They cannot choose the owner's profile photo.
Hide sharing controls for unknown owners. Preserve staff access to removed-vessel history and photos.

Use a labeled dialog. Focus its Close control when it opens, contain keyboard focus, and close with Escape.
Return focus to the invoking control. If deletion removes that control, return focus to the photo section or Add photos action.
Keep caption drafts after failed saves and keep the existing explicit deletion confirmation.
At phone width, wrap controls and fit the image within the viewport.

**Add photos** below the header photo opens a modal with file selection, caption and staff sharing choices.
The owner's camera opens the same modal with **Use the first photo as the profile photo** selected.
Choose files first, then confirm Add photos. Cancel discards the draft; errors preserve caption and unsaved files.
The modal and Logbook composer both say **Drop photos here**, with drag-over feedback and **or choose photos**.
JPEG, PNG and WebP files must be at most 20 MB each. Bad selections keep the existing draft.
Composer selections stay local until Send; Send uploads authorized attachments before submitting the message.
Repeated drops append attachments, up to the existing ten-photo message limit. Partial retries skip files already saved.
Retry skips photos already saved. Closing is disabled during upload, so saved photos cannot be mistaken for cancelled work.
The dialog uses the viewer's shared focus, background and scroll behavior. It does not insert a panel above the Logbook.
Keep composer uploads separate: staff attachments stay private until a successful send shares them.
Photo-only uploads must remain reachable in history, including abandoned private attachments visible to staff.
Refresh the header, visible photos, counts and history after a successful mutation.
Remove the gallery only after every authorized photo and its controls remain reachable through the viewer.

### Issue a permit and return

For #138, show **Issue a permit** only to staff with the existing record-sales permission.
Open `/admin/issue` with the accessible owner membership and vessel as presets.
Validate both against server reads. The existing issue endpoint must validate ownership again when it writes.
If a preset is invalid, show the reason and require a new selection. Never silently issue against a different vessel.
Changing the customer clears the vessel preset. Removed vessels cannot be selected for a new permit.
For an unknown owner or missing membership, explain that a known customer and owned vessel are required.
Do not fabricate an owner or add an owner-assignment operation to this flow.
Keep ordinary Issue a permit available elsewhere through its existing customer-selection workflow.

Add a vessel return link on the issue form and success view. It uses a validated internal vessel route.
Cancel returns without issuing. After success, retain the existing permit and invoice links and offer **Back to vessel**.
Returning reloads the permit summary. Preserve issuance confirmation, billing, required documents and payment behavior.

### Composer and Logbook boundaries

#139 extracts composing UI; adapters retain each existing API and authorization rule.
The person page's existing **Send message** link still opens `ComposeMessage` with its selected recipient.
Reuse the composer there without bypassing audience preview, subject, confirmation or the send-messages permission.
It remains a general message, without a fabricated vessel association.
Permit **Ask for a reply** keeps the existing request-info endpoint and lifecycle restrictions.
Owner replies use the existing in-app submission. No staff channel controls appear for owners.
A server refusal replaces the form with its reason. Removed and unknown-owner vessels retain their visible history.

#140 adds the vessel-specific email choice. In app stays on; Email defaults on for staff when available.
Use supported server capabilities and recorded provider results. SMS stays unavailable until #70 supplies it.
A selected channel or queued attempt does not prove delivery. Historical messages receive no invented delivery badges.
Distinguish **Email sent** from verified delivery if only provider acceptance is recorded.
Do not change required permit notifications or general-message delivery semantics as a side effect.

#142 combines authorized entries at read time, with the composer first and entries newest first.
Group days in the viewer's local timezone. Keep older history reachable.
Deduplicate source records by stable IDs, including message attachments and their photo-added events.
**Messages (N)** counts visible messages. **Photos (N)** counts distinct visible photos.
A message with photos appears in both filters, but once in All. A photo-only row remains reachable in Photos.
Filters and counts use the same authorization rules. Include lifecycle events such as application withdrawal.
Staff keep date, text, minor-event and order controls. The combined view uses its own All, Photos and Messages counts.
Do not show duplicate activity-category counts or a person filter without complete actor relationships for every source.
Retain read markers, requested replies, event links, paging and refresh behavior.
Never expose the admin activity endpoint to the owner to complete their history.

### Work and checks

These details supplement each linked issue's acceptance criteria; they do not mark that issue complete.

| Issue | Additional acceptance detail | Required evidence |
| --- | --- | --- |
| #136 | Facts left; owner reads before editing; header Add photos focuses the existing upload flow; unavailable composer becomes a reason. | Page integration checks for both modes, labels, Save/Cancel, missing data, removal and unknown ownership. Desktop and 390 px staging review. |
| #137 | Owner plus policy-agent contacts only; accurate policy-date summary; authorized membership links and edit destinations. | UI/API checks for missing contacts, future/expired policy, certificate authorization and tenant isolation. |
| #138 | Explicit multi-permit/location rules; validated customer/vessel presets; vessel return link. | UI/service checks for current and historical records, locations, wrong owner, removed vessel, permissions and cross-tenant access. |
| #139 | Shared UI with existing vessel, permit and general-message adapters; drafts survive failure. | Integration checks for request-info transitions, general-message confirmation, private attachments and refusals. |
| #140 | Persist email choice, retain omitted-field behavior, and label only supported send evidence. | Service/API/UI checks for email off, legacy defaults, failed sends and unavailable SMS. |
| #141 | One viewer for header and history, with preserved actions and keyboard focus. | Integration checks for visibility, caption/share/delete/profile mutations, focus and phone layout. |
| #142 | Defined filter counts, stable deduplication, private photo visibility and older history. | Service/UI checks for ordering, lifecycle coverage, counts, read state, refresh, paging and isolation. |

Staging review is required before production. Local checks do not establish deployment or approval.
The work remains local until the user requests a commit, push, pull request or deployment.

### Explicit follow-ups

- #69: linked emergency contacts and authorized people. Do not infer either relationship from free text.
- #70: configured SMS sending and receiving.
- Separate work: vessel-operator relationships, inbound email replies, a general Document model, and multiple linked insurance policies.
- Separate work: staff editing global vessels or policies, and assigning an owner to a discovered vessel.
- Separate work: changing other details pages to match this vessel layout.

## The screens

| Screen | What it shows |
| --- | --- |
| Admin vessel page · desktop | The vessel *Blue Heron*. Header, a left column of facts (Vessel Details, Person Details, Permits, Insurance) and the Logbook on the right. |
| Admin vessel page · phone | The same page at 390 px. The facts come first, then the logbook. |
| MessageComposer (component) | The one shared message box. |
| Message composer · where it goes | Six uses of the composer on different pages and in different states. |

## The page in detail

**Header.** A photo, the vessel name, then make, model and year. Then the registration number and hull ID. Then the owner with email and phone (the phone is a call link), the permit status ("Mooring permit M-114 · Active") and the insurance status ("Insured until Jun 30, 2027"). When a permit here has a location, a small map of mooring M-114 sits in the header, and **Open map →** opens the harbor map. **Add photos** sits under the vessel photo.

**Vessel Details.** Registration number, Hull ID, Make, Model, Year, Color, Length, Beam, Draft, Propulsion, Commercial. Labels come from the vessel type. An **Edit** button.

**Person Details.** Everyone tied to the vessel, each with a role and where the facts come from:
- Maria Costa: Owner, with phone, email, address and a link to her emergency contact (Ana Costa).
- Luis Costa: Operator. "Named on application 2026-0005 · no account."
- Sam Pereira: Insurance agent. "Harborline Mutual · from the insurance policy."

**Permits.** One row per permit or application with its status, term and payment: "Mooring permit M-114 · Active · Sep 28, 2026 – Sep 27, 2027 · Paid", "Application 2026-0003 · Withdrawn". A **+ Issue a permit** button.

**Insurance.** Provider, policy number, expiry date and liability limit, with **View certificate →** and **Edit**.

**Logbook.** The message box sits at the top. Entries are below it, newest first, grouped by day. Filters: All, Photos (6), Messages (2).
- Messages show who sent them, their role, the time, and how they were sent (an **SMS** or **Email** pill; nothing for in-app). They also show "New" and "Asked for a reply" where those apply.
- Photos appear as thumbnails in the entry where they were added, with their sharing state ("shared with the owner", "Not shared").
- System events appear here too: application made, application withdrawn, permit granted.

**Removed vessel.** A banner at the top of the page: "Removed by the owner on Oct 20, 2026. The owner no longer sees this vessel. Its permits, photos and messages stay here." The message box is replaced by a reason.

## Main design decisions

These are the canvas's "Decisions to review" note:

1. The facts sit in a left column and the logbook on the right. On a phone, the facts come first.
2. The header shows the registration number, the owner and the permit status.
3. The logbook shows a thumbnail of each photo where it was added. Filters show All, Photos or Messages. There is no separate photo gallery.
4. The newest logbook entry is at the top, under the message box.
5. Labels come from the vessel type ("Beam", not "BEAM FT").
6. Small labels are slate-500, because slate-400 fails contrast.
7. The message box is one shared component, MessageComposer.
8. When a permit here has a location, the header shows a small map of it. A click opens the harbor map.
9. Person Details lists the owner and the other people tied to the vessel. Each has a role and says where the facts come from.

## MessageComposer

One component sends a message to a person from any page. The page passes in:

| Prop | What it does |
| --- | --- |
| `recipient` | Who gets it ("Maria Costa", "the harbormaster"). |
| `about` | What it is about (a vessel, a permit). Empty shows nothing. |
| `photos` | Shows **Add photos**. |
| `askReply` | Shows **Ask for a reply** (harbormaster only). |
| `channels` | Shows **Send by** (harbormaster only). In app is always on. Email is on by default. |
| `sms` | `"available"` when texting is set up and the person has a phone number. Otherwise the composer shows "SMS · not set up". |
| `disabledReason` | One sentence that replaces the form. |
| `brand` | The municipality color. |

Under the form, a note says how the message will go, such as "Maria Costa gets this in the app and by email. Photos you add go with it." The logbook marks a message that went by email or SMS with a pill.

The six uses on the "where it goes" artboard:
- **Vessel page, harbormaster view:** photos, Ask for a reply, send by email.
- **Vessel page, owner view:** writes to the harbormaster in the app only, so there is no Send by choice.
- **Permit record:** Ask for a reply does the work of today's Request info.
- **Person page:** a general message, about nothing in particular.
- **Texting set up:** SMS appears as a choice.
- **Cannot send:** "You cannot send a message. Maria Costa has no account at Provincetown."

The app has two message boxes today: `web/src/record/ThreadComposer.tsx` (permit record) and `web/src/vessels/VesselComposer.tsx` (vessel page). MessageComposer would replace both.

## The app today (staging, Oct 26, 2026)

The staging vessel page (`web/src/vessels/VesselPage.tsx`) shows three separate parts where this design shows one Logbook:
- `VesselConversation`: the vessel messages and the message box.
- `VesselPhotos`: the photo gallery with upload, captions and sharing.
- `Logbook` (`web/src/activity/Logbook.tsx`, admin only): the activity feed for this vessel. Commit `5fab7a9` (#132) renamed the Live activity page to "Logbook" and made it reusable.

So "Logbook" in the app means the activity feed. In this design it means the conversation, the photos and the events together. A build must make them one thing, or rename one of them.

## Fits with

- **Details page pattern.** The mooring details brief (shared drive, `designs/mooring-details-page/README.md` §0) puts activity in the main column and a Details block in a right rail. This design flips it: the facts are on the left, the logbook is on the right. Pick one before more Details pages are built.
- **Information architecture.** `docs/design-system/information-architecture.md` says that events live in several stores today (the Logbook feed, application events, the admin audit log) and are put together at read time. The longer brief in the shared drive (`designs/information-architecture/README.md`) calls the Logbook "one timeline component filtered by subject". This design is that component for one vessel. The page has no Location field: permits say where the vessel may be, and the logbook shows where it was seen. Person Details uses dated roles (Owner, Operator, Insurance agent), not fixed fields. Insurance is shown as its own block. In the IA it becomes the first Document type.

## Gaps in the original canvas

The canvas shows these as buttons but does not design them. The implementation decisions above now specify their flows:
- The photo viewer. With no gallery, a click on a thumbnail must open a viewer that keeps today's caption, sharing, profile photo and delete controls.
- The Edit forms for vessel, people and insurance.
- Issue a permit from this page.
- The owner's own view of the vessel page. Only the owner's message box is shown.

## Not in the app yet

The design uses these, and the app does not have them:
- An emergency contact that links to a person.
- An "operator" role on a vessel.
- Sending and receiving SMS.
- Email replies that reach the logbook. Today an owner replies only in the app.

## Data in the mockups

All the data is sample data. That covers the vessel, the people, the addresses, the permit and application numbers, the policy and the staff name (Dana Reyes). Phone numbers use 555 and emails use example.com.

## Changes

- Oct 26, 2026: confirmed facts-left layout for #135; recorded owner, edit, viewer, permit and summary flows against staging `7ae7774`.
- Oct 26, 2026: implemented the eight chunks locally. Verification and staging review remain release gates; this note does not close an issue.

- Oct 26, 2026: first export to the shared drive (canvas version 1793046675-7f7e).
- Oct 26, 2026: canvas heading renamed to "Vessel Detail Page" (canvas version 1793047029-8ab0).
- Oct 26, 2026: copied into the repository at `docs/designs/vessel-details/`.
