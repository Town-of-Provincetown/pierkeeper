package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"syscall"

	"github.com/alexedwards/scs/v2"
	sentryhttp "github.com/getsentry/sentry-go/http"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/arelenglish/harbor_master/backend/internal/auth"
	"github.com/arelenglish/harbor_master/backend/internal/db"
	"github.com/arelenglish/harbor_master/backend/internal/errorreport"
	"github.com/arelenglish/harbor_master/backend/internal/tenancy"
	"github.com/arelenglish/harbor_master/backend/internal/webui"
)

// NewRouter wires the middleware chain and mounts the generated handlers.
//
// Middleware order matters: session load → tenant resolution → identity (adds the
// membership for the request's town) → CSRF. Handlers read tenant + identity from context only.
func NewRouter(server *Server, resolver tenancy.Resolver, sessions *scs.SessionManager, store *db.Store, allowedOrigins []string, envBanner, platformHost string) http.Handler {
	// The wrapper parses path/query params then calls the strict handler.
	//
	// Both generated defaults write err.Error() as PLAIN TEXT and log nothing, so a
	// failure outside a handler — a body that won't bind (400) or a handler error (500)
	// — reached the browser as an unparseable body and left no server-side trace at all.
	// That combination makes a production failure undiagnosable: the UI can only say
	// "Something went wrong" and there is nothing to read afterwards. Log both, and
	// answer with the same ErrorResponse shape the rest of the API uses.
	si := ServerInterfaceWrapper{
		Handler: NewStrictHandlerWithOptions(server, nil, StrictHTTPServerOptions{
			// The request body could not be bound to the contract type. That is about
			// the caller's input, so it is safe (and useful) to say what was rejected.
			RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
				log.Printf("api: req=%s bad request %s %s: %v", middleware.GetReqID(r.Context()), r.Method, r.URL.Path, err)
				writeAPIError(w, http.StatusBadRequest, "We couldn't read that request: "+err.Error())
			},
			// A handler returned a non-nil error. Log the detail; tell the caller
			// something generic, since an internal error can carry schema or data
			// details that shouldn't leave the server.
			ResponseErrorHandlerFunc: handlerError,
		}),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("api: req=%s bad path/query %s %s: %v", middleware.GetReqID(r.Context()), r.Method, r.URL.Path, err)
			writeAPIError(w, http.StatusBadRequest, "We couldn't read that request: "+err.Error())
		},
	}

	r := chi.NewRouter()
	r.Use(securityHeaders, middleware.RequestID, middleware.RealIP, middleware.Recoverer)
	// Sentry: a trace for each request, and an issue for each panic. It repanics, so
	// Recoverer still answers 500. Without SENTRY_DSN it does nothing (internal/errorreport).
	r.Use(sentryhttp.New(sentryhttp.Options{Repanic: true}).Handle)
	r.Use(logRefusals(server.recordServerError))
	// One host. Every other host redirects here, before CORS and tenancy, so an alias host
	// never mints a session.
	r.Use(redirectToPlatformHost(platformHost))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Authorization", "Content-Type", "X-CSRF-Token", auth.PurchaseTokenHeader},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(sessions.LoadAndSave)
	r.Use(tenancy.Middleware(resolver, platformHost))
	r.Use(server.validateTestLoginSession)
	r.Use(auth.LoadIdentity(store, sessions))
	r.Use(feedActor) // the live feed's actor: the signed-in person
	r.Use(auth.CSRF(sessions))

	r.Route("/api/v1", func(r chi.Router) {
		// Return 404 for unknown API paths instead of the SPA HTML fallback.
		r.NotFound(http.NotFound)
		r.Get("/health", si.GetHealth)

		// Auth: open endpoints; realm (town vs platform) comes from the resolved path: /<slug> or the root.
		r.Get("/auth/csrf", si.GetCsrf)
		r.Get("/auth/test-login", si.GetTestLogin)
		r.With(server.limitTestLoginUnlock).Post("/auth/test-login/unlock", si.UnlockTestLogin)
		r.Get("/auth/test-login/users", si.ListTestLoginUsers)
		r.Post("/auth/test-login/select", si.SelectTestLoginUser)
		r.Post("/auth/register", si.Register)
		r.Post("/auth/login", si.Login)
		r.Post("/auth/logout", si.Logout)
		r.Get("/auth/me", si.GetMe)
		r.Post("/auth/verify-email", si.VerifyEmail)
		r.Post("/auth/resend-verification", si.ResendVerification)
		r.Post("/auth/request-password-reset", si.RequestPasswordReset)
		r.Post("/auth/set-password", si.SetPassword)
		// Viewer memberships for the chart and town management links.
		// auth.LoadIdentity above sets the principal; GetMemberships self-checks IdentityFrom.
		r.Get("/auth/memberships", si.GetMemberships)

		// Every New England town as GeoJSON, for the map of the region (public; the root and
		// any town). Hand-mounted: a cached, precompressed body (towns_handlers.go).
		r.Get("/towns", server.handleTowns)

		// Postmark open/click/delivery webhook — resolved by provider MessageID, NOT by the town,
		// so it sits outside the tenant-scoped groups. Secret-guarded; hand-mounted (not in spec).
		r.Post("/webhooks/postmark", server.handlePostmarkWebhook)

		// Stripe payment snapshots and Accounts v2 thin events use separate signed
		// destinations. Both resolve account id → tenant, independent of the request host.
		r.Post("/webhooks/stripe", server.handleStripeWebhook)
		r.Post("/webhooks/stripe-v2", server.handleStripeV2Webhook)

		// GitHub App webhook for the tracker mirror (#353). Signature-verified with
		// GITHUB_WEBHOOK_SECRET; CSRF-exempt and host-exempt via /webhooks/.
		r.Post("/webhooks/github", server.handleGitHubWebhook)
		// The unsubscribe link of a tracker email: no session, no key (the token is the proof),
		// and no CSRF token (exempt under /api/v1/tracker/), so the mail program can send it.
		r.Post("/tracker/email-unsubscribe", si.UnsubscribeTrackerEmails)

		// Browser error reports: public, tenant optional, no CSRF token (an error can occur
		// before the token loads; auth.CSRF exempts the path). Rate-limited per client
		// address and body-capped; it only logs and counts.
		r.With(server.limitClientErrors).Post("/client-errors", si.ReportClientError)

		// The feedback button (#25, #434): any signed-in person, at the root or in a town (tenant
		// optional). Hand-mounted to support both JSON and multipart with up to 5 images; the
		// service limits each person to 100 messages an hour by default.
		r.With(auth.RequireAuth).Post("/feedback", server.handleSendFeedback)

		// The agent API of the tracker (#305): a tracker API key in the Authorization header, at
		// the platform root only. It never reads the session; auth.CSRF exempts the path.
		r.Group(func(r chi.Router) {
			r.Use(server.requireTrackerKey)
			r.Get("/tracker/items", si.AgentListTrackerItems)
			r.Get("/tracker/items/{number}", si.AgentGetTrackerItem)
			r.Post("/tracker/items/{number}/comments", si.AgentAddTrackerComment)
			r.Put("/tracker/items/{number}/status", si.AgentSetTrackerStatus)
			r.Get("/tracker/export", si.AgentExportTrackerItems)
			r.Post("/tracker/import", si.AgentImportTrackerItems)
		})

		// Tenant-scoped public reads: 404 in platform context. The harbor map +
		// placement preview are public so visitors can explore before registering.
		r.Group(func(r chi.Router) {
			r.Use(tenancy.RequireTenant)
			r.Get("/tenant", si.GetTenant)
			r.With(noStore).Get("/public/waitlist", si.GetPublicWaitlist)
			r.With(noStore).Get("/public/waitlists", si.ListPublicWaitlists)
			r.Get("/map", si.GetMap)
			// Color-by-depth raster tiles for the MapLibre depth layer. Hand-mounted (binary
			// image/png); the generated strict GetDepthTile is intentionally NOT wired.
			r.Get("/map/depth-tiles/{z}/{x}/{y}", server.handleDepthTile)
			// Side-scan sonar imagery tiles for the MapLibre sonar layer (display-only). Hand-mounted
			// (binary image/png); the generated strict GetSonarTile is intentionally NOT wired.
			r.Get("/map/sonar-tiles/{z}/{x}/{y}", server.handleSonarTile)
			r.Post("/moorings/validate", si.ValidateMooring)
			r.Get("/map/depth-at", si.GetDepthAt)                                    // live depth-on-hover readout (public; tenant required)
			r.Get("/apply/permit-types", si.ListApplyPermitTypes)                    // boater Apply read (auth optional)
			r.Get("/apply/permit-types/by-slug/{slug}", si.GetApplyPermitTypeBySlug) // one active type by slug
			r.Get("/apply/permit-types/{id}/quote", si.QuoteApplyPermitType)         // the apply form's fee estimate
			r.Get("/inventory/available", si.ListAvailableInventory)                 // "What's available" (public; never a holder)
			r.Get("/inventory/by-slug/{slug}", si.GetPublicInventory)                // one tree's public page (never a holder)
			r.Get("/vessel-types", si.ListVesselTypes)                               // seeded vessel types + schemas (auth optional)
			r.Get("/profile-fields", si.GetPublicProfileFields)                      // applicant profile field defs (auth optional)
			r.Post("/applications", si.Apply)                                        // seamless apply (auth optional)
			r.Get("/shop/products", si.ListShopProducts)                             // products sold online (auth optional)
			r.Post("/shop/purchases", si.CreatePurchase)                             // buy online (a guest gives an email)
		})

		// The holder payment routes: a signed-in customer, OR a guest's purchase token, which
		// opens exactly one invoice (auth.RequireAuthOrPurchaseToken; the handlers check the
		// invoice against the grant).
		r.Group(func(r chi.Router) {
			r.Use(tenancy.RequireTenant, auth.RequireAuthOrPurchaseToken(store))
			r.Get("/invoices/{id}", si.GetInvoice)
			r.Get("/invoices/{id}/payment-options", si.GetInvoicePaymentOptions)
			r.With(noStore).Post("/invoices/{id}/checkout", si.StartInvoiceCheckout)
			r.Get("/checkout/status", si.GetCheckoutStatus)
			r.Post("/checkout/cancel", si.CancelCheckout)
		})

		// Applicant's own applications (require auth).
		r.Group(func(r chi.Router) {
			r.Use(tenancy.RequireTenant, auth.RequireAuth)
			// Documents: identity-owned uploads (multipart/binary → hand-mounted, not strict-gen).
			r.Post("/documents", server.handleDocumentUpload)
			r.Get("/documents/{id}", server.handleDocumentDownload)
			r.Delete("/documents/{id}", server.handleDocumentDelete)
			r.Get("/applications/mine", si.ListMyApplications)
			r.Get("/permits/mine", si.ListMyPermits)
			r.Get("/permits/view/{key}", si.GetPermitView)
			r.Get("/permits/{id}", si.GetMyPermit)
			r.Post("/permits/{id}/renew", si.RenewPermit)
			r.Get("/charges/mine", si.GetMyCharges)
			r.Get("/invoices/mine", si.ListMyInvoices)
			// The invoice read and the online payment routes are in the group above (a
			// purchase token may open them too).
			r.Get("/me/action-items", si.ListMyActionItems)
			r.Get("/me/messages", si.ListMyMessages)
			r.Get("/me/account", si.GetMyAccount)
			r.Post("/me/messages/{id}/read", si.MarkMyMessageRead)
			r.Post("/applications/{id}/read", si.MarkApplicationRead)
			r.Post("/applications/{id}/withdraw", si.WithdrawApplication)
			r.Post("/applications/{id}/accept", si.AcceptProposal)
			r.Post("/applications/{id}/decline", si.DeclineProposal)
			r.Post("/applications/{id}/accept-offer", si.AcceptOffer)
			r.Post("/applications/{id}/decline-offer", si.DeclineOffer)
			// Applicant message thread (read + reply; a reply bounces a request-for-info back).
			r.Get("/applications/{id}/messages", si.ListApplicationMessages)
			r.Post("/applications/{id}/messages", si.PostApplicantMessage)

			// Self-service vessels + reusable insurance policies (holder-scoped).
			r.Get("/vessels/mine", si.ListMyVessels)
			r.Post("/vessels", si.CreateVessel)
			r.Get("/vessels/{id}", si.GetVessel)
			r.Put("/vessels/{id}", si.UpdateVessel)
			r.Delete("/vessels/{id}", si.DeleteVessel)
			r.Put("/vessels/{id}/photo-drafts/{draftId}", server.handleVesselPhotoDraftUpload)
			r.Get("/vessels/{id}/photo-drafts/{draftId}", si.GetVesselPhotoDraft)
			r.Delete("/vessels/{id}/photo-drafts/{draftId}", si.DiscardVesselPhotoDraft)
			r.Get("/vessels/{id}/photos", si.ListVesselPhotos)
			r.Post("/vessels/{id}/photos", server.handleVesselPhotoUpload) // multipart: hand-mounted
			r.Patch("/vessels/{id}/photos/{photoId}", si.UpdateVesselPhoto)
			r.Delete("/vessels/{id}/photos/{photoId}", si.DeleteVesselPhoto)
			r.Get("/vessels/{id}/photos/{photoId}/image", server.handleVesselPhotoImage) // binary: hand-mounted
			r.Put("/vessels/{id}/hero", si.SetVesselHero)
			// The vessel conversation with this municipality + the vessel timeline (the owner).
			r.Get("/vessels/{id}/messages", si.GetVesselThread)
			r.Post("/vessels/{id}/messages", si.ReplyToVesselThread)
			r.Post("/vessels/{id}/messages/read", si.MarkVesselThreadRead)
			r.Get("/vessels/{id}/timeline", si.GetVesselTimeline)
			r.Get("/vessels/{id}/records", si.GetVesselRecords)
			// The inbox: every conversation the member has here.
			r.Get("/me/inbox", si.ListMyInbox)
			r.Get("/me/inbox/count", si.GetMyInboxCount)
			r.Get("/insurance-policies/mine", si.ListMyInsurance)
			r.Post("/insurance-policies", si.CreateInsurance)
			// Reads a certificate of insurance into the policy form (multipart: hand-mounted).
			r.Post("/insurance-policies/extract", server.handleInsuranceExtract)
			r.Put("/insurance-policies/{id}", si.UpdateInsurance)
			r.Delete("/insurance-policies/{id}", si.DeleteInsurance)

			// Self-service applicant profile (schema + values; merge-not-blank save).
			r.Get("/me/profile", si.GetMyProfile)
			r.Put("/me/profile", si.SaveMyProfile)
			// The person's profile photo (multipart + binary: hand-mounted, like /documents).
			r.Post("/me/photo", server.handleMyPhotoUpload)
			r.Delete("/me/photo", server.handleMyPhotoDelete)
			r.Get("/me/photo/image", server.handleMyPhotoImage)
		})

		// Routes the console shares with the town admin. A town admin or a super user passes the
		// guard; each handler decides the town (a super user names a town by its slug).
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireStaffOrPlatform)
			r.Put("/admin/navigation", si.SaveAdminNavigation)
			r.Get("/admin/roles", si.ListRoles)
			r.Get("/admin/users", si.ListAdmins)
			r.Post("/admin/users", si.CreateAdmin)
		})

		// Platform console: municipalities, super users, compliance and the tracker. A platform super user
		// only. It does not give town admin access: the town routes need an admin grant.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireSuperAdmin)
			r.Use(platformFeedActor) // console work in a town's Logbook reads as staff, not a resident
			r.Get("/admin/authorities", si.ListAuthorityTowns)
			r.Post("/admin/authorities/activate", si.ActivateAuthority)
			r.Get("/admin/tenants", si.ListTenants)
			r.Post("/admin/tenants", si.CreateTenant)
			r.Get("/admin/tenants/by-slug/{slug}", si.GetTenantBySlug)
			r.Get("/admin/tenants/{id}", si.GetTenantDetail)
			r.Patch("/admin/tenants/{id}", si.UpdateTenant)
			r.Put("/admin/tenants/{id}/location", si.SetTenantLocation)
			r.Put("/admin/tenants/{id}/town", si.SetTenantTown)
			r.Get("/admin/towns", si.SearchTowns)
			r.Get("/admin/towns/geojson", server.handleAdminTowns)
			r.Put("/admin/towns/{geoid}/hidden", si.SetTownHidden)
			// Super users and the compliance section (#10, #266).
			r.Get("/admin/platform/people", si.SearchPlatformPeople)
			r.Put("/admin/platform/people/{id}/super-user", si.SetPlatformSuperUser)
			r.Put("/admin/platform/people/{id}/status", si.SetPlatformAccountStatus)
			r.Post("/admin/platform/people/{id}/password-email", si.SendPlatformPasswordEmail)
			r.Put("/admin/platform/people/{id}/password", si.SetPlatformPassword)
			r.Post("/admin/platform/people/{id}/unlock", si.UnlockPlatformAccount)
			r.Post("/admin/platform/people/{id}/sign-out", si.SignOutPlatformAccount)
			r.Get("/admin/compliance/overview", si.GetComplianceOverview)
			r.Get("/admin/compliance/program", si.GetComplianceProgram)
			r.Put("/admin/compliance/program", si.UpdateComplianceProgram)
			r.Put("/admin/compliance/emails", si.SetComplianceEmails)
			r.Post("/admin/compliance/reviews", si.RecordComplianceReview)
			r.Get("/admin/compliance/providers", si.ListComplianceProviders)
			r.Post("/admin/compliance/providers", si.AddComplianceProvider)
			r.Put("/admin/compliance/providers/{id}", si.UpdateComplianceProvider)
			r.Get("/admin/compliance/devices", si.ListComplianceDevices)
			r.Post("/admin/compliance/devices", si.AddComplianceDevice)
			r.Put("/admin/compliance/devices/{id}", si.UpdateComplianceDevice)
			r.Delete("/admin/compliance/devices/{id}", si.DeleteComplianceDevice)
			r.Get("/admin/compliance/training", si.GetComplianceTraining)
			r.Post("/admin/compliance/training", si.ConfirmComplianceTraining)
			r.Get("/admin/compliance/offboarding", si.ListComplianceOffboarding)
			r.Post("/admin/compliance/offboarding", si.StartComplianceOffboarding)
			r.Put("/admin/compliance/offboarding/{id}", si.UpdateComplianceOffboarding)
			r.Get("/admin/compliance/incidents", si.ListComplianceIncidents)
			r.Post("/admin/compliance/incidents", si.RecordComplianceIncident)
			r.Get("/admin/compliance/monitoring", si.GetComplianceMonitoring)
			r.Post("/admin/compliance/monitoring/{id}/review", si.ReviewComplianceFinding)
			r.Get("/admin/compliance/evidence", si.ListComplianceEvidence)
			r.Post("/admin/compliance/evidence", server.handleAddComplianceEvidence) // multipart
			r.Delete("/admin/compliance/evidence/{id}", si.DeleteComplianceEvidence)
			r.Get("/admin/compliance/evidence/{id}/file", server.handleComplianceEvidenceFile) // a stream
			// The tracker of bugs and feature requests about PierKeeper (#301).
			r.Get("/admin/tracker/items", si.ListTrackerItems)
			r.Post("/admin/tracker/items", si.CreateTrackerItem)
			r.Get("/admin/tracker/items/{number}", si.GetTrackerItem)
			r.Put("/admin/tracker/items/{number}", si.UpdateTrackerItem)
			r.Put("/admin/tracker/items/{number}/column", si.MoveTrackerItemColumn)
			r.Post("/admin/tracker/items/{number}/github-issues/create", si.CreateTrackerItemGithubIssue)
			r.Post("/admin/tracker/items/{number}/github-issues", si.LinkTrackerItemGithubIssue)
			r.Delete("/admin/tracker/items/{number}/github-issues/{issueNumber}", si.UnlinkTrackerItemGithubIssue)
			r.Post("/admin/tracker/items/{number}/links", si.AddTrackerItemLink)
			r.Delete("/admin/tracker/items/{number}/links/{linkId}", si.RemoveTrackerItemLink)
			// GitHub mirror (#353).
			r.Get("/admin/tracker/github/status", si.GetTrackerGithubStatus)
			r.Post("/admin/tracker/github/sync", si.SyncTrackerGithub)
			r.Get("/admin/tracker/github/pull-requests", si.ListTrackerGithubPullRequests)
			// The files of an item and of its comments (#304).
			r.Post("/admin/tracker/items/{number}/attachments", server.handleAddTrackerAttachment) // multipart
			r.Delete("/admin/tracker/items/{number}/attachments/{attachmentId}", si.RemoveTrackerAttachment)
			r.Get("/admin/tracker/items/{number}/attachments/{attachmentId}/file", server.handleTrackerAttachmentFile) // a stream
			// Comments, history and emails (#303).
			r.Get("/admin/tracker/items/{number}/timeline", si.GetTrackerTimeline)
			r.Post("/admin/tracker/items/{number}/comments", si.AddTrackerComment)
			r.Put("/admin/tracker/items/{number}/comments/{commentId}", si.UpdateTrackerComment)
			r.Get("/admin/tracker/email-settings", si.GetTrackerEmailSettings)
			r.Put("/admin/tracker/email-settings", si.UpdateTrackerEmailSettings)
			// The API keys of the agents (#305).
			// Export and import between instances (#333).
			r.Get("/admin/tracker/export", si.ExportTrackerItems)
			r.Post("/admin/tracker/import", si.ImportTrackerItems)
			r.Get("/admin/tracker/api-keys", si.ListTrackerApiKeys)
			r.Post("/admin/tracker/api-keys", si.CreateTrackerApiKey)
			r.Post("/admin/tracker/api-keys/{id}/revoke", si.RevokeTrackerApiKey)
		})

		// Town admin: an admin grant in the town of the path. A super user needs the grant too.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAdmin)
			// HM document review via the usage-link (hand-mounted: binary stream, not strict-gen).
			r.Get("/admin/documents/{id}", server.handleAdminDocumentDownload)
			r.Get("/admin/applications", si.ListApplicationQueue)
			r.Get("/admin/action-items", si.ListAdminActionItems)
			r.Post("/admin/applications/{id}/read", si.MarkApplicationReadAdmin)
			r.Get("/admin/applications/open-count", si.GetOpenApplicationCount)
			r.Get("/admin/applications/{id}", si.GetApplicationDetail)
			r.Get("/admin/permits", si.ListPermits)
			r.Get("/admin/permits/pending-count", si.GetPendingPermitNumberCount)
			r.Post("/admin/permits/issue", si.IssuePermit)
			r.Get("/admin/permits/issue/quote", si.QuoteIssuePermit)
			r.Post("/admin/permits/{id}/revoke", si.RevokePermit)
			r.Post("/admin/permits/{id}/refund", si.RefundPermit)
			r.Post("/admin/permits/run-expiration-sweep", si.RunExpirationSweep)
			r.Post("/admin/permits/{id}/assign-number", si.AssignPermitNumber)
			// Charges ledger (HM): list, record an offline payment, void.
			r.Get("/admin/accounting/earned", si.GetEarnedReport)
			r.Get("/admin/accounting/owed", si.GetOwedReport)
			// The live activity feed: every interaction in the municipality (admin).
			r.Get("/admin/activity", si.ListActivity)
			r.Get("/admin/activity/counts", si.GetActivityCounts)
			r.Get("/admin/charges", si.ListCharges)
			r.Post("/admin/charges/{id}/record-payment", si.RecordChargePayment)
			r.Post("/admin/charges/{id}/void", si.VoidCharge)
			// Invoices (HM): list, manual create, resend email, void, invoice-level payment.
			r.Get("/admin/invoices", si.ListInvoices)
			r.Post("/admin/invoices", si.CreateInvoice)
			r.Post("/admin/invoices/{id}/resend", si.ResendInvoice)
			r.Post("/admin/invoices/send-open", si.SendOpenInvoices)
			r.Post("/admin/invoices/{id}/void", si.VoidInvoice)
			r.Post("/admin/invoices/{id}/record-payment", si.RecordInvoicePayment)
			r.Post("/admin/payments/{id}/refund", si.RefundPayment)
			// Products and counter sales: the catalog and accounts need an admin; recording a
			// sale needs the sales.record permission.
			r.Get("/admin/products", si.ListProducts)
			r.Post("/admin/products", si.CreateProduct)
			r.Put("/admin/products/{id}", si.UpdateProduct)
			r.Delete("/admin/products/{id}", si.DeleteProduct)
			r.With(auth.RequirePermission(auth.PermissionRecordSales)).Post("/admin/sales", si.RecordSale)
			r.Post("/admin/sales/bill-accounts", si.BillAccounts)
			r.Post("/admin/people", si.CreatePerson)
			r.Put("/admin/users/{id}/contact", si.SetPersonContact)
			r.Get("/admin/users/{id}/account", si.GetCustomerAccount)
			r.Put("/admin/users/{id}/account", si.SetCustomerAccount)
			r.Post("/admin/applications/{id}/start-review", si.StartReviewApplication)
			r.Post("/admin/applications/{id}/approve", si.ApproveApplication)
			r.Post("/admin/applications/{id}/reject", si.RejectApplication)
			r.Post("/admin/applications/{id}/grant", si.GrantApplication)
			r.Post("/admin/applications/{id}/propose", si.ProposeApplication)
			// HM message thread + request-info (→ awaiting_applicant).
			r.Post("/admin/applications/{id}/messages", si.PostAdminMessage)
			r.Post("/admin/applications/{id}/request-info", si.RequestApplicationInfo)
			// Waitlist offer cycle (HM): move onto the list, offer a spot, advance the next.
			r.Get("/admin/waitlist", si.GetWaitlist)
			r.Put("/admin/applications/{id}/public-waitlist", si.SetPublicWaitlistDetails)
			r.Post("/admin/applications/{id}/waitlist", si.WaitlistApplication)
			r.Post("/admin/applications/{id}/offer", si.OfferApplication)
			r.Post("/admin/permit-types/{id}/offer-next", si.OfferNextWaitlisted)
			r.Get("/admin/inventory", si.ListInventoryRoots)
			r.Post("/admin/inventory", si.CreateInventoryRoot)
			r.Post("/admin/inventory/import", si.ImportInventory)
			r.Get("/admin/inventory/by-slug/{slug}", si.GetInventoryTreeBySlug)
			r.Get("/admin/inventory/{rootId}", si.GetInventoryTree)
			r.Put("/admin/inventory/{rootId}/traits", si.SaveInventoryTraits)
			r.Post("/admin/inventory/nodes", si.CreateInventoryNode)
			r.Post("/admin/inventory/nodes/bulk", si.BulkCreateInventoryUnits)
			r.Post("/admin/inventory/nodes/{id}/duplicate", si.DuplicateInventoryNode)
			r.Post("/admin/inventory/nodes/{id}/permit-types", si.LinkInventoryPermitType)
			r.Delete("/admin/inventory/nodes/{id}/permit-types/{permitTypeId}", si.UnlinkInventoryPermitType)
			r.Patch("/admin/inventory/nodes/{id}", si.UpdateInventoryNode)
			r.Delete("/admin/inventory/nodes/{id}", si.DeleteInventoryNode)
			r.Get("/admin/users/{id}", si.GetAdminUser)
			r.Get("/admin/users/{id}/vessels", si.GetAdminUserVessels)
			r.Get("/admin/users/{id}/photo/image", server.handleAdminUserPhotoImage) // binary: hand-mounted
			r.Get("/admin/users/{id}/insurance", si.GetAdminUserInsurance)
			r.Get("/admin/users/{id}/profile", si.GetAdminUserProfile)
			r.Get("/admin/users/{id}/permissions", si.GetMemberPermissions)
			r.Put("/admin/users/{id}/permissions", si.SetMemberPermissions)
			r.Put("/admin/users/{id}/role", si.SetMemberRole)
			// Messages to customers: gated by the messages.send permission, not only the role.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequirePermission(auth.PermissionSendMessages))
				r.Get("/admin/messages/channels", si.ListMessageChannels)
				r.Post("/admin/messages/preview", si.PreviewMessageAudience)
				r.Get("/admin/messages", si.ListBroadcasts)
				r.Post("/admin/messages", si.SendBroadcast)
				r.Get("/admin/messages/{id}", si.GetBroadcast)
			})
			r.Post("/admin/users/{id}/deactivate", si.DeactivateAdmin)
			r.Post("/admin/users/{id}/reactivate", si.ReactivateAdmin)
			r.Put("/admin/users/{id}/profile", si.SaveAdminUserProfile)
			r.Get("/admin/vessels", si.ListAdminVessels)
			r.Post("/admin/vessels", si.CreateAdminVessel)
			r.Post("/admin/users/{id}/documents", server.handleAdminCustomerDocumentUpload)
			r.Get("/admin/vessels/{id}", si.GetAdminVessel)
			r.Put("/admin/vessels/{id}/photo-drafts/{draftId}", server.handleAdminVesselPhotoDraftUpload)
			r.Get("/admin/vessels/{id}/photo-drafts/{draftId}", si.GetAdminVesselPhotoDraft)
			r.Delete("/admin/vessels/{id}/photo-drafts/{draftId}", si.DiscardAdminVesselPhotoDraft)
			r.Get("/admin/vessels/{id}/photos", si.ListAdminVesselPhotos)
			r.Post("/admin/vessels/{id}/photos", server.handleAdminVesselPhotoUpload) // multipart: hand-mounted
			// multipart batch (1–10 files, one system entry + one owner email): hand-mounted;
			// see handleAdminVesselPhotoBatch for the contract.
			r.Post("/admin/vessels/{id}/photos/batch", server.handleAdminVesselPhotoBatch)
			r.Post("/admin/vessels/{id}/photos/commit", si.CommitAdminVesselPhotoDrafts)
			r.Patch("/admin/vessels/{id}/photos/{photoId}", si.UpdateAdminVesselPhoto)
			r.Delete("/admin/vessels/{id}/photos/{photoId}", si.DeleteAdminVesselPhoto)
			r.Get("/admin/vessels/{id}/photos/{photoId}/image", server.handleAdminVesselPhotoImage) // binary: hand-mounted
			// The vessel conversation with the owner + the vessel timeline (admin).
			r.Get("/admin/vessels/{id}/messages", si.GetAdminVesselThread)
			r.Post("/admin/vessels/{id}/messages", si.SendAdminVesselMessage)
			r.Post("/admin/vessels/{id}/messages/read", si.MarkAdminVesselThreadRead)
			r.Get("/admin/vessels/{id}/timeline", si.GetAdminVesselTimeline)
			r.Get("/admin/vessels/{id}/records", si.GetAdminVesselRecords)
			// The admin inbox: every resident conversation here (no permission needed).
			r.Get("/admin/inbox", si.ListAdminInbox)
			r.Get("/admin/inbox/count", si.GetAdminInboxCount)

			// Applicant profile-field schema configurator (admin).
			r.Get("/admin/profile-fields", si.GetProfileSchema)
			r.Put("/admin/profile-fields", si.SaveProfileSchema)

			// Harbor geometry editing (tenant admins).
			r.Put("/admin/harbor/settings", si.PutHarborSettings)
			r.Get("/admin/harbors", si.ListHarbors)
			r.Post("/admin/harbors", si.CreateHarbor)
			r.Put("/admin/harbors/{id}", si.UpdateHarbor)
			r.Delete("/admin/harbors/{id}", si.DeleteHarbor)
			r.Get("/admin/harbor/users", si.ListHarborUsers)
			// Depth survey: GET/DELETE via the strict handlers; the POST upload is hand-mounted
			// (multipart) — the generated strict UploadDepthSurvey is intentionally NOT mounted.
			r.Get("/admin/depth-survey", si.GetDepthSurvey)
			r.Post("/admin/depth-survey", server.handleDepthSurveyUpload)
			r.Delete("/admin/depth-survey", si.DeleteDepthSurvey)
			// Sonar imagery survey: GET/DELETE + the job-status poll via the strict handlers; the
			// POST upload is hand-mounted (multipart, streams to staging + enqueues an async
			// windowed ingest) — the generated strict UploadSonarSurvey is NOT mounted.
			r.Get("/admin/sonar-survey", si.GetSonarSurvey)
			r.Get("/admin/sonar-survey/job", si.GetSonarJob)
			r.Post("/admin/sonar-survey", server.handleSonarSurveyUpload)
			r.Delete("/admin/sonar-survey", si.DeleteSonarSurvey)
			// Survey display layers (eelgrass / mooring blocks): import/read/remove a GeoJSON layer.
			r.Post("/admin/survey-layer/{kind}", si.ImportSurveyLayer)
			r.Get("/admin/survey-layer/{kind}", si.GetSurveyLayer)
			r.Delete("/admin/survey-layer/{kind}", si.DeleteSurveyLayer)
			r.Get("/admin/restricted-areas", si.ListRestrictedAreas)
			r.Post("/admin/restricted-areas", si.CreateRestrictedArea)
			r.Put("/admin/restricted-areas/{id}", si.UpdateRestrictedArea)
			r.Delete("/admin/restricted-areas/{id}", si.DeleteRestrictedArea)
			r.Get("/admin/mooring-fields", si.ListMooringFields)
			r.Post("/admin/mooring-fields", si.CreateMooringField)
			r.Put("/admin/mooring-fields/{id}", si.UpdateMooringField)
			r.Delete("/admin/mooring-fields/{id}", si.DeleteMooringField)
			r.Get("/admin/moorings", si.ListMoorings)
			r.Post("/admin/moorings", si.CreateMooring)
			r.Put("/admin/moorings/{id}", si.UpdateMooring)
			r.Delete("/admin/moorings/{id}", si.DeleteMooring)
			r.Get("/admin/structures", si.ListStructures)
			r.Post("/admin/structures", si.CreateStructure)
			r.Put("/admin/structures/{id}", si.UpdateStructure)
			r.Delete("/admin/structures/{id}", si.DeleteStructure)

			// Finance setup: GL-code registry + convenience-fee settings + Stripe
			// Connect onboarding (tenant admins).
			r.Get("/admin/gl-codes", si.ListGLCodes)
			r.Post("/admin/gl-codes", si.CreateGLCode)
			r.Put("/admin/gl-codes/{id}", si.UpdateGLCode)
			r.Delete("/admin/gl-codes/{id}", si.DeleteGLCode)
			r.Get("/admin/finance-settings", si.GetFinanceSettings)
			r.Put("/admin/finance-settings", si.SaveFinanceSettings)
			r.Get("/admin/finance/status", si.GetFinanceStatus)
			r.With(noStore).Post("/admin/finance/connect", si.ConnectFinance)
			r.Post("/admin/finance/disconnect", si.DisconnectFinance)
			r.Post("/admin/finance/bank-payments", si.RequestBankPayments)

			// Permit types: the tenant's catalog of what it issues/charges for (admin).
			r.Get("/admin/permit-types", si.ListPermitTypes)
			r.Get("/admin/permit-types/by-slug/{slug}", si.GetPermitTypeBySlug)
			r.Post("/admin/permit-types", si.CreatePermitType)
			r.Put("/admin/permit-types/{id}", si.UpdatePermitType)
			r.Delete("/admin/permit-types/{id}", si.DeletePermitType)

			// Vessel types: the tenant's vessel-type configurator (admin).
			r.Get("/admin/vessel-types", si.ListAdminVesselTypes)
			r.Get("/admin/vessel-types/by-slug/{slug}", si.GetAdminVesselType)
			r.Post("/admin/vessel-types", si.CreateVesselType)
			r.Put("/admin/vessel-types/{id}", si.UpdateVesselType)
			r.Delete("/admin/vessel-types/{id}", si.DeleteVesselType)
		})
	})

	// Everything that isn't an API route serves the embedded SPA (static assets +
	// index.html fallback). chi calls NotFound only when no route matched, so the
	// /api/v1/* routes above always take precedence.
	// Tideline chart PMTiles files (chart_tiles.go). Mounted at the top level, outside /api/v1.
	r.Get("/tiles/{file}", server.handleChartTile)
	r.Head("/tiles/{file}", server.handleChartTile)
	// The server's own OIDC issuer for Claude workload identity federation (oidc_handlers.go).
	r.Get("/oidc/.well-known/openid-configuration", server.handleOIDCDiscovery)
	r.Get("/oidc/jwks.json", server.handleOIDCJWKS)
	r.NotFound(webui.Handler(envBanner).ServeHTTP)

	return r
}

// noStore prevents embedded Stripe session credentials from entering HTTP caches.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// writeAPIError emits the same ErrorResponse envelope handlers use, so a failure raised
// by the generated wrapper is as readable to the client as one raised deliberately.
// statusClientClosedRequest answers a request that the client closed before the answer
// (the nginx code 499). It is below 500, so it makes no Sentry issue and no 5xx alert.
const statusClientClosedRequest = 499

// handlerError answers a handler that returned an error. Log the detail; tell the caller
// something generic, since an internal error can carry schema or data details that
// shouldn't leave the server.
//
// One exception: the client closed the request (the person left the page). Then the
// request's context is canceled and the query stopped with "context canceled", or the
// write of the answer failed with "broken pipe" or "connection reset by peer". Nothing
// failed on the server, and nobody reads the answer. That is an Info line, not an issue.
func handlerError(w http.ResponseWriter, r *http.Request, err error) {
	if clientClosed(r, err) {
		slog.InfoContext(r.Context(), "api: the client closed the request", "req", middleware.GetReqID(r.Context()),
			"method", r.Method, "path", r.URL.Path)
		writeAPIError(w, statusClientClosedRequest, "The request was canceled.")
		return
	}
	// Error level: the line also goes to Sentry as an issue (internal/errorreport).
	slog.ErrorContext(r.Context(), "api: handler error", "req", middleware.GetReqID(r.Context()),
		"method", r.Method, "path", r.URL.Path, "err", err)
	writeAPIError(w, http.StatusInternalServerError,
		"Something went wrong on our end. The harbormaster's team has been notified.")
}

// clientClosed reports whether err comes from a client that closed the request: a query
// stopped by the canceled request context, or a write to a connection that the client
// closed. The write error can come before the server cancels the context.
func clientClosed(r *http.Request, err error) bool {
	if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
		return true
	}
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorResponse{Message: message})
}

// writeAPIErrorField is writeAPIError with the offending input named (convention #9).
func writeAPIErrorField(w http.ResponseWriter, status int, message, field string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorResponse{Message: message, Field: fieldPtr(field)})
}

// writeJSON answers a hand-mounted handler with a JSON body.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// logRefusals logs every non-2xx response with its method, path and status.
//
// Two outages tonight were invisible for the same reason: nothing recorded that a request
// had been refused. Wrapper-level errors are logged at their handlers, but a handler that
// answers 400/403/409 directly still left no trace, so "the save does nothing" could not
// be told apart from "the request never arrived". GETs are skipped (a 404 probe is noise);
// a refused mutation is always worth a line.
//
// Every line carries the chi request id. That id is the seam for automatic error
// reporting later: a user-reported failure, a log line and (once the header is surfaced
// to the client) the browser's own record can all be tied to the same request without
// anyone guessing from timestamps.
//
// It is also the one place every response passes through, so it counts each 5xx for the
// server-error alert (onServerError; see SetAlerter): a strict-handler error, a handler
// that answers 500 itself and a hand-mounted handler all reach it.
func logRefusals(onServerError func(r *http.Request, status int)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Echo the id so it is visible in the browser's network tab and can be quoted in
			// a bug report. Set before the handler writes, or it never reaches the response.
			if id := middleware.GetReqID(r.Context()); id != "" {
				w.Header().Set("X-Request-Id", id)
			}
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			ctx, reported := errorreport.Track(r.Context())
			r = r.WithContext(ctx)
			next.ServeHTTP(ww, r)
			status := ww.Status()
			if status >= 400 && r.Method != http.MethodGet {
				log.Printf("api: req=%s %s %s -> %d", middleware.GetReqID(r.Context()), r.Method, r.URL.Path, status)
			}
			// Every 5xx is a Sentry issue (convention #24). A handler that logged its error
			// at the Error level made the issue already, with the cause; for one that did
			// not, this is the issue. The health check's 503 has its own monitor.
			if status >= 500 && !reported() && !strings.HasSuffix(r.URL.Path, "/api/v1/health") {
				slog.ErrorContext(r.Context(), "api: server error without a logged cause",
					"req", middleware.GetReqID(r.Context()), "method", r.Method, "path", r.URL.Path, "status", status)
			}
			if status >= 500 && onServerError != nil {
				onServerError(r, status)
			}
		})
	}
}
