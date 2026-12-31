import AdminInventoryRecords from "./pages/AdminInventoryRecords";
import PlacePage from "./inventory/PlacePage";
import { Routes, Route, Navigate, useLocation, useParams } from "react-router";
import { contextHref, currentBasePath, useContextSlug } from "./tenant/context";
import { rootAuthHref } from "./auth/safeNext";
import { LeaveFor } from "./auth/LeaveFor";
import { TenantThemeProvider, useTenant } from "./tenant/TenantThemeProvider";
import { AuthProvider, useAuth } from "./auth/AuthProvider";
import { AppLayout } from "./nav/AppLayout";
import { RequireAdmin, RequireAuth, RequirePermission, RequireSuperAdmin } from "./auth/guards";
import { PERMISSION_RECORD_SALES, PERMISSION_SEND_MESSAGES } from "./auth/permissions";
import Harbor from "./pages/Harbor";
import Landing from "./pages/Landing";
import Region from "./pages/Region";
import Municipalities from "./pages/Municipalities";
import Municipality from "./pages/Municipality";
import AuthorityCompare from "./pages/AuthorityCompare";
import PlatformPeople from "./compliance/PlatformPeople";
import PlatformTwoFactor from "./compliance/PlatformTwoFactor";
import MapCatalogs from "./pages/MapCatalogs";
import ComplianceOverview from "./compliance/ComplianceOverview";
import ProgramPage from "./compliance/ProgramPage";
import EvidencePage from "./compliance/EvidencePage";
import ProvidersPage from "./compliance/ProvidersPage";
import DevicesPage from "./compliance/DevicesPage";
import TrainingPage from "./compliance/TrainingPage";
import OffboardingPage from "./compliance/OffboardingPage";
import IncidentsPage from "./compliance/IncidentsPage";
import MonitoringPage from "./compliance/MonitoringPage";
import TrackerList from "./tracker/TrackerList";
import TrackerNew from "./tracker/TrackerNew";
import TrackerProgress from "./tracker/TrackerProgress";
import TrackerItemPage from "./tracker/TrackerItemPage";
import TrackerApiKeys from "./tracker/TrackerApiKeys";
import TrackerUnsubscribe from "./tracker/TrackerUnsubscribe";
import Login from "./pages/Login";
import Register from "./pages/Register";
import SetPassword from "./pages/SetPassword";
import RequestReset from "./pages/RequestReset";
import VerifyEmail from "./pages/VerifyEmail";
import VerifyEmailChange from "./pages/VerifyEmailChange";
import AdminUsers from "./pages/AdminUsers";
import PersonPage from "./people/PersonPage";
import IssuePermitPage from "./issue/IssuePermitPage";
import SellPage from "./sales/SellPage";
import LogbookPage from "./activity/LogbookPage";
import HarborIncidentsPage from "./incidents/IncidentsPage";
import IncidentDetailPage from "./incidents/IncidentDetailPage";
import SharedIncidentReportPage from "./incidents/SharedIncidentReportPage";
import AdminDesk from "./pages/AdminDesk";
import AdminProducts from "./sales/AdminProducts";
import AdminVessels from "./pages/AdminVessels";
import AdminVesselCreate from "./vessels/AdminVesselCreate";
import AdminAccounting from "./pages/AdminAccounting";
import AdminMessages from "./messages/AdminMessages";
import AdminPersonThreadPage from "./messages/AdminPersonThreadPage";
import ComposeMessage from "./messages/ComposeMessage";
import MessageDetail from "./messages/MessageDetail";
import { Inbox, InboxMessagePage } from "./messages/Inbox";
import { OfficeThreadPage } from "./messages/OfficeThreadPage";
import AdminConsole from "./pages/AdminConsole";
import AdminWaitlists from "./pages/AdminWaitlists";
import AdminHarbor from "./pages/AdminHarbor";
import AdminAreas from "./pages/AdminAreas";
import AreaPage from "./areas/AreaPage";
import AdminSecurity from "./pages/AdminSecurity";
import SchemaPage from "./schema/SchemaPage";
import BulkInspectionsPage from "./moorings/BulkInspectionsPage";
import AdminMoorings from "./pages/AdminMoorings";
import MooringPage from "./moorings/MooringPage";
import AdminPatons from "./patons/AdminPatons";
import AdminPatonDetail from "./patons/AdminPatonDetail";
import AdminPatonReport from "./patons/AdminPatonReport";
import AdminPermitTypes from "./pages/AdminPermitTypes";
import AdminVesselTypes from "./pages/AdminVesselTypes";
import AdminProfileFields from "./pages/AdminProfileFields";
import AdminFinances from "./pages/AdminFinances";
import AdminInventory from "./pages/AdminInventory";
import AdminInventoryTree from "./pages/AdminInventoryTree";
import AdminInventoryImport from "./pages/AdminInventoryImport";
import InvoicePage from "./invoice/InvoicePage";
import SendSelectedInvoicesPage from "./invoice/SendSelectedInvoicesPage";
import CheckoutReturn from "./pages/CheckoutReturn";
import MyProfile from "./pages/MyProfile";
import Apply from "./pages/Apply";
import PublicWaitlist from "./pages/PublicWaitlist";
import Available from "./pages/Available";
import InventoryPage from "./pages/InventoryPage";
import MyApplications from "./pages/MyApplications";
import PermitRecord from "./record/PermitRecord";
import MyVessels from "./pages/MyVessels";
import VesselPage from "./vessels/VesselPage";
import MyInsurance from "./pages/MyInsurance";
import MyDocuments from "./pages/MyDocuments";
import MyPayments from "./payments/MyPayments";
import NotFound from "./pages/NotFound";

// main.tsx renders App inside tenant/ContextShell: FlashProvider, then a router keyed by the
// town. App holds TenantThemeProvider → AuthProvider → the routes, so a change of town
// remounts all three.

// The root path depends on the context:
//   - in a town ("/<slug>/") it always shows the town's harbor map;
//   - at the root it shows the marketing Landing when signed out, and the map of the towns
//     (Region) when signed in; /explore is the map for everyone. It never redirects anyone: the landing by role applies only at
//     sign-in (auth/landing.ts, Login). Visiting /towns redirects to /.
// RedirectTowns forwards legacy /towns bookmarks to the root chart /.
function RedirectTowns() {
  const slug = useContextSlug();
  return slug ? <LeaveFor href={contextHref(null, "/")} /> : <Navigate to="/" replace />;
}

// RedirectPermit forwards the legacy /account/permits/:id URL to the canonical /permits/:key.
function RedirectPermit() {
  const { id } = useParams<{ id: string }>();
  return <Navigate to={`/permits/${id}`} replace />;
}

// ConsoleIndex sends /console to the town queue in a town, or the platform list at the root.
export function ConsoleIndex() {
  const slug = useContextSlug();
  return <Navigate to={slug ? "/console/permits?tab=queue" : "/console/authorities"} replace />;
}

// RedirectLegacyAuthority forwards legacy /console/municipalities/:slug to /console/authorities/:slug.
export function RedirectLegacyAuthority() {
  const { slug } = useParams<{ slug: string }>();
  return <Navigate to={`/console/authorities/${slug}`} replace />;
}

// RedirectAdminToConsole forwards legacy /admin and /admin/* URLs to /console/*, keeping query and hash.
export function RedirectAdminToConsole() {
  const { pathname, search, hash } = useLocation();
  const rest = pathname === "/admin" || pathname === "/admin/" ? "" : pathname.slice("/admin".length);
  return <Navigate to={`/console${rest}${search}${hash}`} replace />;
}

// In a town, sign-in is at the root: /provincetown/login goes to /login?next=/provincetown/.
function ToRootAuth({ page }: { page: string }) {
  const { search } = useLocation();
  return <LeaveFor href={rootAuthHref(page, search, currentBasePath())} />;
}

// /explore (`explore`) is the map for everyone. A visitor sees the landing page's map, the content
// slid away; a signed-in person sees the same map as at "/". The same Root serves both paths, so
// a visitor's click on "Explore the harbors" keeps the page, and the map slides into view. In a
// town /explore goes to the town's home.
function Root({ explore = false }: { explore?: boolean }) {
  const tenant = useTenant();
  const { me, loading } = useAuth();
  if (tenant) return explore ? <Navigate to="/" replace /> : <Harbor />;
  if (loading) return null; // avoid flashing Landing before auth resolves
  if (me) return <Region />;
  return <Landing explore={explore} />;
}

export default function App() {
  // The town of this router, or null at the root. In a town the sign-in pages leave for the root.
  const slug = useContextSlug();
  return (
      <TenantThemeProvider>
        <AuthProvider>
          <Routes>
          {/* Every page is framed by the navigation of its area (nav/AppLayout). */}
          <Route element={<AppLayout />}>
          <Route path="/" element={<Root />} />
          <Route path="/explore" element={<Root explore />} />
          <Route path="/towns" element={<RedirectTowns />} />
          <Route path="/waitlists" element={<PublicWaitlist />} />
          <Route path="/available" element={<Available />} />
          <Route path="/inventory/:slug" element={<InventoryPage />} />
          <Route path="/apply" element={<Apply />} />
          <Route path="/apply/:slug" element={<Apply />} />
          <Route path="/login" element={slug ? <ToRootAuth page="login" /> : <Login />} />
          <Route path="/register" element={slug ? <ToRootAuth page="register" /> : <Register />} />
          <Route path="/set-password" element={slug ? <ToRootAuth page="set-password" /> : <SetPassword />} />
          <Route path="/reset" element={slug ? <ToRootAuth page="reset" /> : <RequestReset />} />
          <Route path="/verify-email" element={slug ? <ToRootAuth page="verify-email" /> : <VerifyEmail />} />
          <Route path="/verify-email-change" element={slug ? <ToRootAuth page="verify-email-change" /> : <VerifyEmailChange />} />
          <Route path="/unsubscribe" element={<TrackerUnsubscribe />} />
          <Route path="/console" element={<ConsoleIndex />} />
          <Route path="/admin" element={<RedirectAdminToConsole />} />
          <Route path="/admin/*" element={<RedirectAdminToConsole />} />
          <Route
            path="/console/users"
            element={
              <RequireAdmin>
                <AdminUsers />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/users/:id"
            element={
              <RequireAdmin>
                <PersonPage mode="admin" />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/messages"
            element={
              <RequireAdmin>
                <AdminMessages />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/messages/new"
            element={
              <RequirePermission permission={PERMISSION_SEND_MESSAGES}>
                <ComposeMessage />
              </RequirePermission>
            }
          />
          <Route
            path="/console/messages/people/:userId"
            element={
              <RequireAdmin>
                <AdminPersonThreadPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/messages/:id"
            element={
              <RequirePermission permission={PERMISSION_SEND_MESSAGES}>
                <MessageDetail />
              </RequirePermission>
            }
          />
          <Route
            path="/account/messages"
            element={
              <RequireAuth>
                <Inbox />
              </RequireAuth>
            }
          />
          <Route
            path="/account/messages/office"
            element={
              <RequireAuth>
                <OfficeThreadPage />
              </RequireAuth>
            }
          />
          <Route
            path="/account/messages/:id"
            element={
              <RequireAuth>
                <InboxMessagePage />
              </RequireAuth>
            }
          />
          <Route
            path="/console/accounting"
            element={
              <RequireAdmin>
                <AdminAccounting />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/vessels"
            element={
              <RequireAdmin>
                <AdminVessels />
              </RequireAdmin>
            }
          />
          <Route path="/console/vessels/new" element={<RequireAdmin><AdminVesselCreate /></RequireAdmin>} />
          <Route
            path="/console/vessels/:id"
            element={
              <RequireAdmin>
                <VesselPage mode="admin" />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/permits"
            element={
              <RequireAdmin>
                <AdminConsole />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/waitlists"
            element={
              <RequireAdmin>
                <AdminWaitlists />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/waitlists/:id"
            element={
              <RequireAdmin>
                <PermitRecord mode="admin" defaultBack={{ to: "/console/waitlists", label: "Waitlists" }} />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/issue"
            element={
              <RequireAdmin>
                <IssuePermitPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/sell"
            element={
              <RequirePermission permission={PERMISSION_RECORD_SALES}>
                <SellPage />
              </RequirePermission>
            }
          />
          <Route
            path="/console/activity"
            element={
              <RequireAdmin>
                <LogbookPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/incidents"
            element={
              <RequireAdmin>
                <HarborIncidentsPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/incidents/shared/:shareId"
            element={
              <RequireAdmin>
                <SharedIncidentReportPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/incidents/:id"
            element={
              <RequireAdmin>
                <IncidentDetailPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/desk"
            element={
              <RequireAdmin>
                <AdminDesk />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/products"
            element={
              <RequireAdmin>
                <AdminProducts />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/harbor"
            element={
              <RequireAdmin>
                <AdminHarbor />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/areas"
            element={
              <RequireAdmin>
                <AdminAreas />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/areas/:kind/:id"
            element={
              <RequireAdmin>
                <AreaPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/security"
            element={
              <RequireAdmin>
                <AdminSecurity />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/schema"
            element={
              <RequireAdmin>
                <SchemaPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/moorings"
            element={
              <RequireAdmin>
                <AdminMoorings />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/moorings/log-inspections"
            element={
              <RequireAdmin>
                <BulkInspectionsPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/moorings/:id"
            element={
              <RequireAdmin>
                <MooringPage />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/patons"
            element={
              <RequireAdmin>
                <AdminPatons />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/patons/:id"
            element={
              <RequireAdmin>
                <AdminPatonDetail />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/patons/:id/cg-2554"
            element={
              <RequireAdmin>
                <AdminPatonReport />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/permit-types"
            element={
              <RequireAdmin>
                <AdminPermitTypes />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/permit-types/:slug"
            element={
              <RequireAdmin>
                <AdminPermitTypes />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/vessel-types"
            element={
              <RequireAdmin>
                <AdminVesselTypes />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/vessel-types/:slug"
            element={
              <RequireAdmin>
                <AdminVesselTypes />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/profile-fields"
            element={
              <RequireAdmin>
                <AdminProfileFields />
              </RequireAdmin>
            }
          />
          <Route path="/console/inventory-records/:rootId" element={<RequireAdmin><AdminInventoryRecords /></RequireAdmin>} />
          <Route path="/console/inventory-records/:rootId/:unitId" element={<RequireAdmin><PlacePage /></RequireAdmin>} />
          <Route
            path="/console/inventory"
            element={
              <RequireAdmin>
                <AdminInventory />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/inventory/import"
            element={
              <RequireAdmin>
                <AdminInventoryImport />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/inventory/:slug"
            element={
              <RequireAdmin>
                <AdminInventoryTree />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/finances"
            element={
              <RequireAdmin>
                <AdminFinances />
              </RequireAdmin>
            }
          />
          <Route
            path="/invoices/:id"
            element={
              <RequireAuth>
                <InvoicePage mode="personal" />
              </RequireAuth>
            }
          />
          <Route
            path="/checkout/return"
            element={
              <RequireAuth allowPurchaseToken>
                <CheckoutReturn />
              </RequireAuth>
            }
          />
          <Route
            path="/applications"
            element={
              <RequireAuth>
                <MyApplications />
              </RequireAuth>
            }
          />
          <Route
            path="/account"
            element={
              <RequireAuth>
                <PersonPage mode="personal" />
              </RequireAuth>
            }
          />
          <Route
            path="/account/profile"
            element={
              <RequireAuth>
                <MyProfile />
              </RequireAuth>
            }
          />
          <Route
            path="/account/vessels"
            element={
              <RequireAuth>
                <MyVessels />
              </RequireAuth>
            }
          />
          <Route
            path="/account/vessels/:id"
            element={
              <RequireAuth>
                <VesselPage mode="personal" />
              </RequireAuth>
            }
          />
          <Route
            path="/account/payments"
            element={
              <RequireAuth>
                <MyPayments />
              </RequireAuth>
            }
          />
          <Route
            path="/account/insurance"
            element={
              <RequireAuth>
                <MyInsurance />
              </RequireAuth>
            }
          />
          <Route
            path="/account/documents"
            element={
              <RequireAuth>
                <MyDocuments />
              </RequireAuth>
            }
          />
          <Route
            path="/permits/:key"
            element={
              <RequireAuth>
                <PermitRecord mode="personal" />
              </RequireAuth>
            }
          />
          {/* The same record, from the console side: always the admin record page. */}
          <Route
            path="/console/permits/:key"
            element={
              <RequireAdmin>
                <PermitRecord mode="admin" />
              </RequireAdmin>
            }
          />
          {/* Dedicated console review screen for sending open invoices to selected people or permits. */}
          <Route
            path="/console/invoices/send-selected"
            element={
              <RequireAdmin>
                <SendSelectedInvoicesPage />
              </RequireAdmin>
            }
          />
          {/* The same invoice, from the console side: read-only, no payment controls. */}
          <Route
            path="/console/invoices/:id"
            element={
              <RequireAdmin>
                <InvoicePage mode="admin" />
              </RequireAdmin>
            }
          />
          {/* Legacy boater permit URL → the canonical show page (keeps old email CTAs working). */}
          <Route path="/account/permits/:id" element={<RedirectPermit />} />
          {/* Legacy queue URL → the console's Queue tab (keeps email/nav links + bookmarks working). */}
          <Route path="/console/applications" element={<Navigate to="/console/permits?tab=queue" replace />} />
          <Route
            path="/console/applications/:id"
            element={
              <RequireAdmin>
                <PermitRecord mode="admin" />
              </RequireAdmin>
            }
          />
          <Route
            path="/console/authorities"
            element={
              <RequireSuperAdmin>
                <Municipalities />
              </RequireSuperAdmin>
            }
          />
          <Route
            path="/console/authorities/compare"
            element={
              <RequireSuperAdmin>
                <AuthorityCompare />
              </RequireSuperAdmin>
            }
          />
          <Route
            path="/console/authorities/:slug"
            element={
              <RequireSuperAdmin>
                <Municipality />
              </RequireSuperAdmin>
            }
          />
          <Route
            path="/console/authorities/:slug/research"
            element={
              <RequireSuperAdmin>
                <Municipality />
              </RequireSuperAdmin>
            }
          />
          <Route path="/console/municipalities" element={<Navigate to="/console/authorities" replace />} />
          <Route path="/console/municipalities/:slug" element={<RedirectLegacyAuthority />} />
          <Route path="/console/platform/people" element={<RequireSuperAdmin><PlatformPeople /></RequireSuperAdmin>} />
          <Route path="/console/platform/schema" element={<RequireSuperAdmin><SchemaPage key="platform" platform /></RequireSuperAdmin>} />
          <Route path="/console/platform/two-factor" element={<RequireSuperAdmin><PlatformTwoFactor /></RequireSuperAdmin>} />
          <Route path="/console/platform/map-catalogs" element={<RequireSuperAdmin><MapCatalogs /></RequireSuperAdmin>} />
          <Route path="/console/compliance" element={<RequireSuperAdmin><ComplianceOverview /></RequireSuperAdmin>} />
          <Route path="/console/compliance/program" element={<RequireSuperAdmin><ProgramPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/evidence" element={<RequireSuperAdmin><EvidencePage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/providers" element={<RequireSuperAdmin><ProvidersPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/devices" element={<RequireSuperAdmin><DevicesPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/training" element={<RequireSuperAdmin><TrainingPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/offboarding" element={<RequireSuperAdmin><OffboardingPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/incidents" element={<RequireSuperAdmin><IncidentsPage /></RequireSuperAdmin>} />
          <Route path="/console/compliance/monitoring" element={<RequireSuperAdmin><MonitoringPage /></RequireSuperAdmin>} />
          <Route path="/console/tracker" element={<RequireSuperAdmin><TrackerList /></RequireSuperAdmin>} />
          <Route path="/console/tracker/new" element={<RequireSuperAdmin><TrackerNew /></RequireSuperAdmin>} />
          <Route path="/console/tracker/progress" element={<RequireSuperAdmin><TrackerProgress /></RequireSuperAdmin>} />
          <Route path="/console/tracker/api-keys" element={<RequireSuperAdmin><TrackerApiKeys /></RequireSuperAdmin>} />
          <Route path="/console/tracker/:number" element={<RequireSuperAdmin><TrackerItemPage /></RequireSuperAdmin>} />
          {/* An address that no route above matches. */}
          <Route path="*" element={<NotFound />} />
          </Route>
          </Routes>
        </AuthProvider>
      </TenantThemeProvider>
  );
}
