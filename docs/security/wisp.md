# Written information security program

**Status: draft for adoption. Version 1, October 26, 2026. Refs #10.**

The Town of Provincetown now operates PierKeeper. Counsel must review the sections below
that were written when a private company operated the software.

This program covers PierKeeper's handling of personal information in electronic and paper records.
It includes customer, employee, temporary worker, and contractor information when applicable.
The [assessment](201-cmr-17-assessment.md) records implementation evidence and open work.
The [incident procedure](incident-response.md) forms part of this program.
Writing this program does not establish that its controls operate or that the business complies.

## Adoption and responsibility

Management must complete these fields before adopting this program.
Role names below assign duties; they do not confirm that anyone has accepted them.

| Field | Required record |
| --- | --- |
| Legal entity operating PierKeeper | Town of Provincetown (migration 0174; editable on the console's Program page) |
| Management approver and adoption date | Pending: record it on the console's Program page |
| Designated employee responsible for this program | Arel English (November 2, 2026) |
| Backup employee and incident contact method | Pete Whinn (November 2, 2026); the contact method is on the console's Program page |
| Engineering and operations lead | The responsible person, unless management names someone else |
| Personnel and vendor lead | The responsible person, unless management names someone else |
| Counsel and municipal incident contacts | On the console's Program page (Incident contacts) |
| Restricted evidence register and access group | The platform console, Compliance → Evidence; access: the super users only |
| Next review date | Set at adoption, no later than one year after adoption |

Management provides resources and resolves overdue risks.
The designated employee maintains this program, the inventory, the risk register, and the evidence register.
Engineering implements and verifies technical controls.
The personnel lead records training, access changes, and disciplinary action.
The vendor lead records provider reviews and contracts.
Management may assign several duties to one person, but must name a backup.

The designated employee maintains the security program for the company operating PierKeeper.
That appointment does not require every municipal customer to appoint an employee under this company program.
Each municipality should identify a separate security and incident contact under the service agreement.
Record who controls municipal staff access, devices, records, retention decisions, and incident notifications.
The company's designated employee coordinates those contacts and the provider responsibilities.
Municipal contacts do not replace the company's designated employee or backup.

## Scope and classification

Use [201 CMR 17.02](https://www.mass.gov/regulations/201-CMR-1700-standards-for-the-protection-of-personal-information-of-ma-residents) for the legal definitions.
Covered personal information combines a Massachusetts resident's first name or first initial and last name with specified sensitive identifiers.
Those identifiers include Social Security numbers, driver's license or state ID numbers, and qualifying financial account or card numbers.
The definition excludes information lawfully obtained from public sources and government records lawfully available to the public.

The regulation excludes Commonwealth agencies and political subdivisions from its definition of a person.
That exclusion does not establish an exemption for the private business operating PierKeeper.
Receiving, processing, storing, or accessing covered information can bring that business within scope.
Management and counsel must record the applicable legal entity and its duties for each service.
Chapter 93H separately addresses breach notices for persons and agencies.

Protect credentials, contact details, insurance records, and location information even when they do not meet that narrow definition.
An insurance policy number or vessel registration number alone is not automatically a covered identifier.
Uploaded driver's licenses can contain covered information.
Arbitrary fields, messages, attachments, and logs can also contain it.

Public-record disclosure decisions require a separate municipal policy and legal review.
This program neither authorizes publication nor prohibits the selected public waitlist fields in issue #36.
Review each intended public field against its actual content, authority, and audience.
Do not infer that all municipal data is public or that all names are covered personal information.

## Inventory, collection, and retention

The designated employee maintains an inventory for every system and provider handling protected information.
Record the data, purpose, source, volume, responsible person, access group, recipients, location, retention rule, and deletion method.
Record whether records include covered personal information and why.
Use the [assessment inventory](201-cmr-17-assessment.md#data-inventory) as the starting point.
Confirm actual record counts and data categories without copying personal information into this repository.

Collect only information needed for an approved business purpose.
Prefer a verification result over an identifier or a complete identity document when the municipality permits it.
Keep full payment credentials in the approved payment provider's collection flow.
Do not request Social Security numbers in ordinary application fields or messages.
Inspect new field definitions and upload requirements before enabling them.

Record retention periods with the municipality and counsel.
Include legal holds and municipal records requirements before approving disposal.
Finalized permit documents require an approved retention procedure; the current deletion lock is not a retention schedule.
Include database rows, bucket objects, failed uploads, exports, logs, emails, model requests, and backups.
Verify deletion outcomes and record retry work when a provider operation fails.
Record when retained backups expire and prevent deleted records from reappearing after restoration.
Shred paper records and securely erase or destroy retired media using approved procedures.

## Risk assessment and change review

Assess internal and external threats before adoption, at least annually, and after material changes.
Material changes include new providers, public fields, data types, municipalities, authentication flows, and infrastructure.
Assess account compromise, excessive access, tenant leaks, lost devices, unsafe uploads, outages, and mistaken disclosure.
Evaluate employee compliance, training, and methods for detecting and preventing failures.
Consider the business's size, scope, resources, data volume, and confidentiality needs.
Record likelihood, impact, existing safeguards, remaining risk, an accountable person, target date, and verification evidence.
Use the assessment's risk register to prioritize implementation.
Do not mark a control complete solely because a policy describes it.

## Access and credentials

Give each worker an individual account with only the access their duties require.
A platform super user reaches the data of a town in the application only with an admin grant in that town. The grant writes a platform audit row. Direct database access is a separate control and does not change.
Record approval before granting application, database, bucket, repository, provider, or log access.
Use supported password managers and unique credentials.
Remove vendor default credentials before use.
Use multifactor authentication for staff provider accounts where available; this is an additional program safeguard.
Do not share accounts, passwords, API keys, reset links, or session tokens.
Store secrets in approved secret storage, outside source control and ordinary logs.

The application must hash passwords and one-time authentication tokens before persistence.
Enforce password rules on the server when creating or changing credentials.
Preserve active-account checks and tenant authorization on each request.
Limit repeated authentication attempts using controls that work across replicas and restarts.
Test account recovery without creating an account-disclosure channel or a permanent denial of service.
The local implementation limits five failed password attempts within 15 minutes per global identity.
It locks password login for 15 minutes without extending the deadline for blocked attempts.
Successful login or a verified password reset clears the limit.
Verify this control after an authorized staging deployment and separately address broader request abuse.

Review privileged access quarterly and after duty changes.
At termination, remove access before or when the worker leaves.
Disable the relevant global identity, or block the person in a town (the town record), without disrupting authorized access at other municipalities.
Revoke provider access, active sessions, personal tokens, repository access, and shared secrets the worker knew.
Record the reviewer, completion time, and verification result.
Do not rely on application deactivation to revoke provider or previously downloaded data access.

## Storage, transmission, and devices

Encrypt covered records crossing public networks or wireless connections.
Verify HTTPS and certificate validation at the public edge, object store, email provider, payment provider, and model provider.
Verify database transport for each actual connection path, including maintenance and backups.
Do not treat a private hostname or a configuration default as encryption evidence.
Record each provider's storage encryption, backup protections, and key access as additional risk controls.
Password hashing does not encrypt uploaded documents or database records.

Use approved devices with full-disk encryption, screen locks, current patches, and supported malware protection.
Enable regular security updates and verify protection status.
Restrict public network exposure with current firewall rules and reviewed service access.
Record the division of responsibility between the provider and PierKeeper.
Document technical limitations and remediation; a limitation does not establish an exemption.

Keep personal information off portable devices unless a task requires it and an authorized person approves it.
Encrypt approved copies and removable media.
Use approved encrypted transfer channels.
Keep paper records and devices in locked areas or containers.
Track records transported outside business premises and secure them during transit.
Do not leave records in unattended vehicles, personal email, or unapproved cloud storage.
Use synthetic data for development and review whenever possible.
Approve, minimize, and protect any necessary production export before creating it.

## Providers and system maintenance

Review each provider before granting access and at least annually thereafter.
Include Railway hosting, database and bucket storage, Postmark, Stripe, Anthropic, GitHub, and any support or monitoring tools with access.
Record actual products, subprocessors, data sent, security evidence, retention, deletion, and incident contacts.
Require appropriate safeguards in the applicable contract.
Review notification terms, access restrictions, return or deletion duties, and provider changes.
Provider reputation or an SDK dependency does not prove contractual safeguards.
Approve certificate processing by the model provider before sending real documents.
Authentication to that provider does not establish acceptable handling or retention of document contents.

Keep operating systems, containers, dependencies, and protection software current.
Review automated scans and apply supported security updates.
Record urgent vulnerability decisions and remediation dates.
Preserve security checks and tenant isolation tests.
Test backups and restoration in an approved isolated environment once a year.
Record it on the console's Evidence page as "Backup restore test"; the Overview shows when it is due.
Record the restored sample, access checks, result, recovery time, and cleanup.

## Monitoring, incidents, and personnel

Assign a person to receive urgent incident reports.
The server checks the Logbook of every municipality each day (the console's Monitoring page).
It looks for bulk document access by one staff member and for repeated or many account locks.
When it finds nothing, it records a monthly evidence entry by itself, and nobody is emailed.
When it finds something, it emails the super users; a super user reviews each finding and records the result.
An unexpected finding is handled as a possible incident.
Review authentication abuse, privilege changes, unexpected document access, provider access, and unusual exports.
Use availability alerts as supporting signals; they do not replace monitoring for unauthorized access.
Restrict access to audit records and protect them against unauthorized changes.
Set approved retention and escalation rules for security logs.
Exclude passwords, bearer tokens, complete payment credentials, and document bodies from ordinary logs.
The local mailer changes omit message contents and token links from fallback and blocked-mail logs.
Use approved recipient inboxes for deployed email tests and synthetic capture for automated tests.
Review historical mail logs and verify the change after an authorized deployment.

Anyone who suspects an incident must immediately contact the designated employee or backup.
Follow the [incident procedure](incident-response.md), including evidence preservation and mandatory review after a breach.
Record actions, decisions, notification duties, and corrective work.

Train permanent, temporary, and contract workers before access and regularly afterward.
This program sets annual refresher training and training after relevant changes.
Cover phishing, passwords, provider access, records outside the workplace, document handling, and incident reporting.
Record attendance, completion, policy acknowledgement, and a practical exercise.
Evaluate compliance during access and risk reviews.
Management applies documented disciplinary measures for violations, including access suspension and appropriate employment or contract action.
Apply those measures consistently and in accordance with applicable agreements and law.

## Evidence and review

Keep this program readily accessible to authorized workers.
Keep operational evidence in the restricted register, outside this repository when it contains sensitive details.
The register is the platform console's Compliance section: Evidence, Providers, Devices, Training, Offboarding, and Incidents and drills.
Each record needs a control reference, environment, date, responsible person, result, restricted evidence link, and next review date.
Record exceptions with scope, risk, temporary safeguards, an expiry date, and management approval.
Exceptions cannot waive statutory requirements.

Review the complete program at least annually and whenever business practices materially affect protected information.
Review it after each breach and record necessary changes.
Management approves revisions and communicates them to affected workers.
Issue #10 closed when the Compliance console shipped on production (release `0d62290`, November 2, 2026).
Track all remaining adoption, review, and evidence conditions in the platform console's **Compliance Overview** (`/console/compliance`).
Closing issue #10 is not a compliance claim; do not publish a compliance claim until every Overview item is complete and counsel agrees.
