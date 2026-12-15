import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { useNavArea } from "../nav/AppLayout";
import { useFrameMap } from "../map/useFrameMap";
import { useFrameReady, useFrameTowns, useRegisterChartSearch } from "../map/MapFrame";
import type { StartView } from "../map/startView";
import { prefersReducedMotion } from "../lib/reducedMotion";
import { ChartControls } from "../tideline/ChartControls";
import { TownSheet } from "../tideline/TownSheet";
import { useChartSelection } from "./Region";
import "./Landing.css";

// Where the map behind the landing page starts: New England, with the coast in view. It applies
// only when the landing page makes the map (the frame creates it once).
const LANDING_START: StartView = { center: [-70.9, 42.6], zoom: 6 };

// whenIdle runs fn after the first paint, when the browser has nothing else to do. The landing
// text never waits for the map: the page asks for the map from here.
function whenIdle(fn: () => void): () => void {
  if (typeof window.requestIdleCallback === "function") {
    const id = window.requestIdleCallback(fn, { timeout: 1500 });
    return () => window.cancelIdleCallback?.(id);
  }
  const id = window.setTimeout(fn, 200);
  return () => window.clearTimeout(id);
}

const VIEWS = ["Harbor map", "Applications", "Payments"] as const;
type View = (typeof VIEWS)[number];

function Arrow() {
  return <span aria-hidden="true">↗</span>;
}
function Mark() {
  return (
    <svg viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <path
        d="M16 5v20M10 12h12M5 19c0 7 11 9 11 9s11-2 11-9M5 19l-2 4m24-4 2 4"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
      />
      <circle cx="16" cy="5" r="3" fill="currentColor" />
    </svg>
  );
}
function Brand() {
  return (
    <span className="landing-brand">
      <Mark />
      PierKeeper<span className="brand-dot">.</span>
    </span>
  );
}

// Landing is the public page for a visitor who is not signed in. It shows at "/" over the one map of the
// towns (map/MapFrame.tsx), and at "/explore" (`explore`) the content slides away and the same
// map is the page. One component serves both paths, so the navigation between them keeps the
// page and the map, and the slide is a CSS transition.
export default function Landing({ explore = false }: { explore?: boolean }) {
  usePageTitle(explore ? "Map of the harbors" : "Provincetown Harbor");
  // The public page has its own header; /explore keeps the floating resident bar.
  useNavArea(explore ? null : "none");

  // The map is made after the first paint (or at once for a link to /explore).
  const [idle, setIdle] = useState(false);
  useEffect(() => whenIdle(() => setIdle(true)), []);
  const showMap = explore || idle;
  const mapReady = useFrameReady();
  const { towns, failed } = useFrameTowns();
  const {
    selectedTownId,
    selectedTown,
    harborData,
    loadingHarbor,
    publicFacts,
    loadingFacts,
    factsError,
    retryFacts,
    flyTo,
    selectTownFromMap,
    selectTownFromSearch,
    clearSelection,
    openTown,
  } = useChartSelection("anon", towns);
  useRegisterChartSearch(explore ? selectTownFromSearch : null);

  useEffect(() => {
    if (!explore) clearSelection();
  }, [explore, clearSelection]);

  const slot = useFrameMap({
    identity: "anon",
    brand: "#0f172a",
    layers: "none",
    start: LANDING_START,
    label: "Map of the harbors of New England",
    interactive: explore,
    drift: !explore,
    baseStyle: "chart",
    showTownMarks: explore,
    selectedTown: explore ? selectedTownId : null,
    onSelectTown: explore ? selectTownFromMap : undefined,
    flyTo: explore ? flyTo : null,
  });

  // After a click on the call to action, focus goes to the heading of the map overlay. A link
  // straight to /explore leaves the focus alone.
  const heading = useRef<HTMLHeadingElement>(null);
  const first = useRef(true);
  useEffect(() => {
    const wasFirst = first.current;
    first.current = false;
    if (explore && !wasFirst) heading.current?.focus({ preventScroll: true });
  }, [explore]);

  return (
    <div className="landing" data-explore={explore ? "true" : undefined} data-motion={prefersReducedMotion() ? "reduced" : undefined}>
      {showMap && (
        <div className="landing-map" data-ready={mapReady ? "true" : undefined} aria-hidden={explore ? undefined : true} inert={!explore}>
          <div ref={slot} className="landing-map-slot" />
        </div>
      )}
      {explore && (
        <div
          role="region"
          aria-label="Explore the harbors"
          className="tideline-type pointer-events-none fixed inset-x-0 bottom-0 top-[var(--env-banner-h,0px)] z-20"
        >
          <h1 ref={heading} tabIndex={-1} className="sr-only">
            Explore the harbors
          </h1>
          <ChartControls
            failed={failed}
            bottomLeftSlot={
              <Link
                to="/"
                className={`tideline-glass-place pointer-events-auto min-h-11 items-center rounded-full px-4 text-sm font-medium text-[#0D1B1E] hover:text-[#A8146A] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] ${selectedTown ? "hidden md:inline-flex" : "inline-flex"}`}
              >
                About PierKeeper
              </Link>
            }
          />
          {selectedTown && (
            <TownSheet
              town={selectedTown}
              harborData={harborData}
              loadingHarbor={loadingHarbor}
              publicFacts={publicFacts}
              loadingFacts={loadingFacts}
              factsError={factsError}
              onRetryFacts={retryFacts}
              onClose={clearSelection}
              onShowMoorings={openTown}
            />
          )}
        </div>
      )}
      <div className="landing-content" inert={explore}>
      <a className="landing-skip" href="#main">
        Skip to content
      </a>
      <header className="landing-nav landing-container">
        <a href="#" aria-label="PierKeeper home">
          <Brand />
        </a>
        <nav aria-label="Main navigation">
          <a className="landing-nav-section" href="#product">
            The harbor
          </a>
          <a className="landing-nav-section" href="#office">
            The office
          </a>
          <Link to="/explore">Map</Link>
          <Link to="/login">Sign in</Link>
        </nav>
      </header>
      <main id="main">
        <section className="landing-hero landing-container">
          <div className="hero-copy">
            <p className="landing-eyebrow">
              <span className="status-dot" /> TOWN OF PROVINCETOWN
            </p>
            <h1>
              A clearer view.
              <br />A better-run <span>harbor.</span>
            </h1>
            <p className="hero-description">
              PierKeeper is the harbor system for Provincetown. Residents
              apply for permits and pay invoices here. The harbor office
              manages the waterfront in the same place.
            </p>
            <div className="hero-actions">
              <Link className="landing-button landing-button-map" to="/explore">
                Explore the harbors <span aria-hidden="true">→</span>
              </Link>
              <Link className="landing-text-link" to="/login">
                Sign in <Arrow />
              </Link>
            </div>
            <p className="hero-note">
              Owned by the Town of Provincetown.
            </p>
          </div>
          <div className="hero-coordinate" aria-hidden="true">
            <span>OFFICE ↔ WATERFRONT</span>
            <span>ONE SHARED VIEW</span>
          </div>
          <p className="hero-map-credit">
            Map data ©{" "}
            <a href="https://www.openstreetmap.org/copyright">OpenStreetMap contributors</a>
          </p>
        </section>
        <div className="landing-solid">
        <section className="landing-container landing-preview">
          <ProductPreview />
        </section>
        <section
          className="landing-scope"
          aria-label="Supported waterfront services"
        >
          <div className="landing-container">
            <p>
              PROVINCETOWN HARBOR.
              <br />
              <strong>ONE PLACE TO WORK.</strong>
            </p>
            <span>Mooring permits</span>
            <span>Kayak storage</span>
            <span>Waitlists</span>
            <span>Vessel records</span>
            <span>Online payments</span>
          </div>
        </section>
        <section id="product" className="landing-container landing-section">
          <div className="section-intro">
            <p className="landing-eyebrow">LESS ADMIN. MORE VISIBILITY.</p>
            <h2>
              Everything connected.
              <br />
              <span>Every record in its place.</span>
            </h2>
            <p>
              Move from scattered records to a shared view of your harbor. Find
              the application, vessel, permit, and payment together.
            </p>
          </div>
          <div className="landing-feature-grid">
            <article className="feature-map">
              <div className="feature-number">01 / KNOW YOUR HARBOR</div>
              <h3>
                Every mooring.
                <br />
                The full picture.
              </h3>
              <p>
                See assigned locations, harbor boundaries, and restricted
                waters. Open a mooring to find its permit and vessel details.
              </p>
              <ProductImage
                name="harbor"
                alt="PierKeeper map with its actual navigation and mooring markers"
              />
            </article>
            <article className="feature-review">
              <div className="feature-number">02 / KEEP WORK MOVING</div>
              <h3>
                From application
                <br />
                to assigned permit.
              </h3>
              <p>
                Review requests, manage waitlists, and keep messages with the
                application. Give residents a clear view of their progress.
              </p>
              <ProductImage
                name="applications"
                alt="Actual application queue with review actions and sample applicants"
              />
            </article>
            <article className="feature-payments">
              <div>
                <div className="feature-number">03 / SIMPLIFY PAYMENTS</div>
                <h3>
                  Town revenue.
                  <br />
                  Straight to the town.
                </h3>
                <p>
                  Residents pay invoices online. Payments settle to the
                  municipality’s connected bank account, with charges organized
                  by your GL codes.
                </p>
              </div>
              <ProductImage
                name="invoice"
                alt="Actual PierKeeper paid invoice with sample permit charges"
              />
            </article>
          </div>
        </section>
        <section id="office" className="landing-municipalities">
          <div className="landing-container landing-section">
            <div className="municipal-heading">
              <div>
                <p className="landing-eyebrow">
                  FOR THE HARBOR OFFICE AND RESIDENTS
                </p>
                <h2>
                  A better day for the office.
                  <br />
                  <span>A simpler path for residents.</span>
                </h2>
              </div>
              <Mark />
            </div>
            <div className="audience-grid">
              <article>
                <span className="audience-label">FOR THE HARBOR OFFICE</span>
                <h3>One place to get the work done.</h3>
                <p>
                  Review applications, find vessel records, manage permits, and
                  track payments without switching between separate systems.
                </p>
                <ul>
                  <li>Staff access based on assigned roles</li>
                  <li>Configurable permit types and application fields</li>
                  <li>A history of administrative changes</li>
                </ul>
              </article>
              <article>
                <span className="audience-label">FOR RESIDENTS</span>
                <h3>The town portal.</h3>
                <p>
                  Residents use the Provincetown portal. They can apply, share
                  documents, check progress, and pay invoices online.
                </p>
                <ul>
                  <li>The town name and colors</li>
                  <li>Vessel and insurance records in one account</li>
                  <li>Application messages and status updates</li>
                </ul>
              </article>
            </div>
          </div>
        </section>
        <section className="landing-container landing-section landing-start">
          <div>
            <p className="landing-eyebrow">HOW TO BEGIN</p>
            <h2>
              Your harbor.
              <br />
              <span>Open it here.</span>
            </h2>
            <p>
              Residents sign in to apply and pay. Staff sign in to review
              applications and manage the harbor.
            </p>
            <Link className="landing-button" to="/login">
              Sign in <Arrow />
            </Link>
          </div>
          <ol>
            {[
              [
                "Sign in",
                "Use the email the harbor office has for you.",
              ],
              [
                "Open the map",
                "See moorings and the harbor from the public map.",
              ],
              [
                "Do the work",
                "Residents apply and pay. Staff review and record the result.",
              ],
            ].map(([title, text], i) => (
              <li key={title}>
                <span>0{i + 1}</span>
                <div>
                  <h3>{title}</h3>
                  <p>{text}</p>
                </div>
              </li>
            ))}
          </ol>
        </section>
        <section className="landing-container landing-faq">
          <p className="landing-eyebrow">A FEW USEFUL DETAILS</p>
          {[
            [
              "What can a resident apply for?",
              "Permit types can cover moorings, kayak storage, and other waterfront permits. Each type has its own fields, price, and location rules.",
            ],
            [
              "Where do online payments go?",
              "Payments are processed through the municipality’s connected Stripe account and paid out to its bank account. Municipal permit revenue does not pass through a PierKeeper bank account.",
            ],
            [
              "Do residents need to contact the office to apply?",
              "Residents can submit applications, provide vessel information, and check application progress through the municipal portal. Staff manage reviews and follow-up messages in PierKeeper.",
            ],
          ].map(([q, a]) => (
            <details key={q}>
              <summary>
                {q}
                <span aria-hidden="true">+</span>
              </summary>
              <p>{a}</p>
            </details>
          ))}
        </section>
        <section className="landing-cta">
          <div className="landing-container">
            <p className="landing-eyebrow">PROVINCETOWN HARBOR</p>
            <h2>
              Less paperwork.
              <br />
              More waterfront.
            </h2>
            <Link className="landing-button landing-button-light" to="/login">
              Sign in <Arrow />
            </Link>
            <p>Staff and residents use the same sign-in.</p>
            <div className="cta-rings" aria-hidden="true" />
          </div>
        </section>
        </div>
      </main>
      <footer className="landing-solid landing-footer-wrap">
        <div className="landing-container landing-footer">
          <Brand />
          <p>Harbor software for the Town of Provincetown.</p>
          <Link to="/login">
            Sign in <Arrow />
          </Link>
          <small>© {new Date().getFullYear()} Town of Provincetown</small>
        </div>
      </footer>
      </div>
    </div>
  );
}

const SCREENSHOTS: Record<
  View,
  { name: string; alt: string; description: string }
> = {
  "Harbor map": {
    name: "harbor",
    alt: "PierKeeper harbor map with municipal navigation, map controls, and sample moorings",
    description:
      "The harbor map, with the same navigation and controls your staff use.",
  },
  Applications: {
    name: "applications",
    alt: "PierKeeper Permits & applications page showing the queue and staff review actions",
    description:
      "The application queue, with applicant details and review actions together.",
  },
  Payments: {
    name: "payments",
    alt: "PierKeeper Payments tab showing invoices, payment status, and balances",
    description:
      "The Payments tab, with invoice status, balances, and payment records.",
  },
};

function ProductImage({ name, alt }: { name: string; alt: string }) {
  return (
    <figure className="product-feature-image">
      <img
        src={`/product/${name}.jpg`}
        alt={alt}
        width="1200"
        height="800"
        loading="lazy"
      />
      <figcaption>Actual product screen · Fictional sample data</figcaption>
    </figure>
  );
}

function ProductPreview() {
  const [view, setView] = useState<View>("Harbor map");
  const screen = SCREENSHOTS[view];
  return (
    <section
      className="product-preview product-screenshots"
      aria-label="Product screenshots"
    >
      <div className="screenshot-toolbar">
        <span>INSIDE PIERKEEPER</span>
        <div role="group" aria-label="Choose a product screen">
          {VIEWS.map((item) => (
            <button
              key={item}
              aria-pressed={view === item}
              onClick={() => setView(item)}
            >
              {item}
            </button>
          ))}
        </div>
      </div>
      <figure aria-live="polite">
        <a
          href={`/product/${screen.name}.jpg`}
          target="_blank"
          rel="noreferrer"
          aria-label={`Open full-size ${view.toLowerCase()} screenshot (new tab)`}
        >
          <img
            src={`/product/${screen.name}.jpg`}
            alt={screen.alt}
            width="1200"
            height="800"
          />
        </a>
        <figcaption>
          <p>{screen.description}</p>
          <span>Actual product · Sample data · Click to enlarge</span>
        </figcaption>
      </figure>
      {view === "Harbor map" && (
        <p className="screenshot-attribution">
          Map data ©{" "}
          <a href="https://www.openstreetmap.org/copyright">
            OpenStreetMap contributors
          </a>
        </p>
      )}
    </section>
  );
}
