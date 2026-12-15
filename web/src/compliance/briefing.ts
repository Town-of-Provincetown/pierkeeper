// The security briefing (#266, 201 CMR 17.04(8) and 17.03(2)(b)). Each super user reads it
// and confirms once a year. When the text changes, change BRIEFING_VERSION here AND
// compliance.BriefingVersion in backend/internal/compliance/people.go: everyone must then
// read and confirm the new text.

export const BRIEFING_VERSION = "2026-12";

export const BRIEFING: { heading: string; points: string[] }[] = [
  {
    heading: "What we protect",
    points: [
      "The law (201 CMR 17.00) protects a Massachusetts resident's name together with a Social Security number, a driver's license or state ID number, or a bank or card number.",
      "PierKeeper stores uploaded driver's licenses and insurance documents. Treat all resident data as private, even when the law does not name it.",
    ],
  },
  {
    heading: "Passwords and sign-in",
    points: [
      "Use a different password for each service, and keep them in a password manager.",
      "Turn on two-step sign-in for Railway, GitHub, Google, Postmark, Stripe and Anthropic.",
      "Never share a password, a reset link, an API key or a session. Each person has their own account.",
    ],
  },
  {
    heading: "Email and links",
    points: [
      "Look at the sender before you open an attachment or a link. Do not enter a password on a page that an email opened.",
      "If an email asks for a password, a payment or data, check with the sender by another channel.",
    ],
  },
  {
    heading: "Your computer",
    points: [
      "Keep disk encryption, automatic updates, the firewall and malware protection on. Lock the screen when you leave it.",
      "Record the check of your computer on the Devices page once a year.",
    ],
  },
  {
    heading: "Handling resident data",
    points: [
      "Keep resident data in PierKeeper. Do not copy it into personal email, chat or unapproved cloud storage.",
      "Download production data only when a task needs it. Delete the copy when the task is done.",
      "Use synthetic data for development and tests.",
      "Use only the providers on the Providers page. Review a new provider before you send it any data.",
    ],
  },
  {
    heading: "Access",
    points: [
      "Have only the access your work needs.",
      "When someone leaves, start their record on the Offboarding page the same day, and remove their access everywhere.",
    ],
  },
  {
    heading: "When something goes wrong",
    points: [
      "Examples: a lost laptop, an email sent to the wrong person, a leaked key, a strange sign-in.",
      "Tell the responsible person or the backup at once (see the Program page). Do not wait until you are sure.",
      "Do not delete logs or evidence. Follow docs/security/incident-response.md and record it on the Incidents page.",
    ],
  },
  {
    heading: "Responsibility",
    points: [
      "Breaking these rules can lead to the removal of access and to other measures under the rules of the Town of Provincetown.",
    ],
  },
];
