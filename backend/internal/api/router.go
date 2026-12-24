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

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/errorreport"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/webui"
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
			var pfe *InvalidParamFormatError
			if errors.As(err, &pfe) && pfe.ParamName != "" {
				writeAPIErrorField(w, http.StatusBadRequest, "We couldn't read that request: "+err.Error(), pfe.ParamName)
				return
			}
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
		ExposedHeaders:   []string{"X-Total-Count", "X-Has-More"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(sessions.LoadAndSave)
	r.Use(tenancy.Middleware(resolver, platformHost))
	r.Use(server.validateTestLoginSession)
	if server.SharedDevAdmin {
		r.Use(server.sharedDevIdentity)
	} else {
		r.Use(auth.LoadIdentityWithClock(store, sessions, server.now))
	}
	r.Use(feedActor) // the live feed's actor: the signed-in person
	r.Use(auth.CSRF(sessions))
	r.Use(server.requireTwoFactor) // a session weaker than the place needs gets 403 two_factor (#634)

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
		r.Post("/auth/preview-sign-in", si.PreviewSignIn)
		r.Post("/auth/register", si.Register)
		r.Post("/auth/login", si.Login)
		r.Post("/auth/logout", si.Logout)
		r.Post("/auth/impersonation/stop", si.StopImpersonation)
		r.Get("/auth/me", si.GetMe)
		r.Post("/auth/verify-email", si.VerifyEmail)
		r.Post("/auth/confirm-email-change", si.ConfirmEmailChange)
		r.Post("/auth/resend-verification", si.ResendVerification)
		r.Post("/auth/request-password-reset", si.RequestPasswordReset)
		r.Post("/auth/set-password", si.SetPassword)
		// Two-factor sign-in (#632). The sign-in step needs a pending sign-in, not a session.
		r.Post("/auth/two-factor/sign-in", si.TwoFactorSignIn)
		r.Post("/auth/two-factor/email-code", si.SendTwoFactorEmailCode)
		// Passkeys (#633): the second step, and a sign-in with only a passkey.
		r.Post("/auth/two-factor/passkey/options", si.BeginTwoFactorPasskey)
		r.With(limitPasskeyBody).Post("/auth/two-factor/passkey", si.TwoFactorPasskeySignIn)
		r.Post("/auth/passkey/options", si.BeginPasskeyLogin)
		r.With(limitPasskeyBody).Post("/auth/passkey", si.PasskeyLogin)
		r.With(auth.RequireAuth).Get("/me/two-factor", si.GetTwoFactor)
		r.With(auth.RequireAuth).Post("/me/two-factor/check", si.CheckTwoFactor)
		r.With(auth.RequireAuth).Post("/me/two-factor/password-check", si.CheckTwoFactorPassword)
		r.With(auth.RequireAuth).Post("/me/two-factor/totp/setup", si.BeginTotpSetup)
		r.With(auth.RequireAuth).Post("/me/two-factor/totp", si.AddTotpFactor)
		r.With(auth.RequireAuth).Post("/me/two-factor/email/setup", si.BeginEmailFactorSetup)
		r.With(auth.RequireAuth).Post("/me/two-factor/email", si.AddEmailFactor)
		r.With(auth.RequireAuth).Post("/me/two-factor/passkey/check/options", si.BeginPasskeyCheck)
		r.With(auth.RequireAuth, limitPasskeyBody).Post("/me/two-factor/passkey/check", si.CheckTwoFactorPasskey)
		r.With(auth.RequireAuth).Post("/me/two-factor/passkey/setup", si.BeginPasskeySetup)
		r.With(auth.RequireAuth, limitPasskeyBody).Post("/me/two-factor/passkey", si.AddPasskeyFactor)
		r.With(auth.RequireAuth).Delete("/me/two-factor/factors/{factorId}", si.RemoveFactor)
		r.With(auth.RequireAuth).Post("/me/two-factor/recovery-codes", si.NewRecoveryCodes)
		r.With(auth.RequireAuth).Post("/me/email-change", si.RequestEmailChange)
		r.With(auth.RequireAuth).Post("/me/email-change/resend", si.ResendEmailChange)
		r.With(auth.RequireAuth).Delete("/me/email-change", si.CancelEmailChange)
		// Viewer memberships for the chart and town management links.
		// auth.LoadIdentity above sets the principal; GetMemberships self-checks IdentityFrom.
		r.Get("/auth/memberships", si.GetMemberships)
		r.Get("/auth/emails", si.ListAuthEmails)
		r.Post("/auth/merge/start", si.StartAccountMerge)
		r.Post("/auth/merge/verify", si.VerifyAccountMerge)
		r.Post("/auth/merge/execute", si.ExecuteAccountMerge)

		// Every New England town as GeoJSON, for the map of the region (public; the root and
		// any town). Hand-mounted: a cached, precompressed body (towns_handlers.go).
		r.Get("/towns", server.handleTowns)
		// Approved public researched facts for a town (public; the root and any town).
		r.Get("/towns/{geoid}/facts", si.GetTownPublicFacts)
		// Approved public Authority logos (public; approved only, never proposed/rejected).
		r.Get("/towns/{geoid}/logo", server.handleGetTownLogo)
		r.Get("/authorities/{slug}/logo", server.handleGetAuthorityLogo)
		// Public search for harbors and visible moorings across active Authorities.
		r.Get("/chart/search", si.SearchChart)
		// Role-scoped universal search across people, vessels, moorings, slips, and permits (#69).
		r.With(auth.RequireAuth).Get("/search", si.UniversalSearch)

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

		// The agent API of the tracker (#305, #423): a tracker API key in the Authorization header,
		// at the platform root only. It never reads the session; auth.CSRF exempts the path.
		r.Group(func(r chi.Router) {
			r.Use(server.requireAgentKey(tracker.KeyScopeTracker))
			r.Get("/tracker/items", si.AgentListTrackerItems)
			r.Get("/tracker/items/{number}", si.AgentGetTrackerItem)
			r.Post("/tracker/items/{number}/comments", si.AgentAddTrackerComment)
			r.Put("/tracker/items/{number}/status", si.AgentSetTrackerStatus)
			r.Get("/tracker/export", si.AgentExportTrackerItems)
			r.Post("/tracker/import", si.AgentImportTrackerItems)
		})

		// Research API (#425): a research-scoped API key in the Authorization header,
		// at the platform root only. Calling /<slug>/api/v1/research/* returns 404.
		r.Group(func(r chi.Router) {
			r.Use(server.requireAgentKey(tracker.KeyScopeResearch))
			r.Get("/research/queue", si.GetResearchQueue)
			r.Get("/research/authorities/{slug}/facts", si.GetResearchAuthorityFacts)
			r.Post("/research/authorities/{slug}/submissions", si.SubmitResearchAuthorityFacts)
			r.Post("/research/authorities/{slug}/logo", server.handleAgentUploadAuthorityLogo)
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
			r.Get("/inventory/nodes/{id}/photos", si.ListInventoryNodePhotos)        // public place photos (#7)
			r.Get("/inventory/photos/{photoId}/image", server.handleGetInventoryPhotoImage)
			r.Get("/vessel-types", si.ListVesselTypes)          // seeded vessel types + schemas (auth optional)
			r.Get("/profile-fields", si.GetPublicProfileFields) // applicant profile field defs (auth optional)
			r.Post("/applications", si.Apply)                   // seamless apply (auth optional)
			r.Get("/shop/products", si.ListShopProducts)        // products sold online (auth optional)
			r.Post("/shop/purchases", si.CreatePurchase)        // buy online (a guest gives an email)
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
			// Documents: identity-owned uploads (multipart/binary → hand-mounted, not strict-gen),
			// plus the caller's authorized document projection.
			r.Post("/documents", server.handleDocumentUpload)
			r.Get("/documents/mine", si.ListMyDocuments)
			r.Post("/documents/{id}/check", si.CheckDocument)
			r.Post("/documents/{id}/restore", si.RestoreDocument)
			r.Get("/documents/{id}", server.handleDocumentDownload)
			r.Delete("/documents/{id}", server.handleDocumentDelete)
			r.Get("/evidence", si.ListEvidence)
			r.Post("/evidence", si.CreateEvidence)
			r.Get("/evidence/{id}", si.GetEvidence)
			r.Patch("/evidence/{id}", si.UpdateEvidence)
			r.Post("/evidence/{id}/check", si.CheckEvidence)
			r.Post("/evidence/{id}/replace", si.ReplaceEvidence)
			r.Get("/applications/mine", si.ListMyApplications)
			r.Get("/permits/mine", si.ListMyPermits)
			r.Get("/permits/view/{key}", si.GetPermitView)
			r.Get("/permits/{id}", si.GetMyPermit)
			r.Post("/permits/{id}/renew", si.RenewPermit)
			r.Post("/permits/{id}/vessels", si.RequestAddPermitVessel)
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
			r.Post("/vessels/{id}/photos/{photoId}/restore", si.RestoreVesselPhoto)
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
			// Direct office thread with the harbormaster's office.
			r.Get("/me/office-thread", si.GetMyOfficeThread)
			r.Post("/me/office-thread/messages", si.SendMyOfficeMessage)
			r.Post("/me/office-thread/read", si.MarkMyOfficeThreadRead)
			r.Get("/insurance-policies/mine", si.ListMyInsurance)
			r.Post("/insurance-policies", si.CreateInsurance)
			// Reads a certificate of insurance into the policy form (multipart: hand-mounted).
			r.Post("/insurance-policies/extract", server.handleInsuranceExtract)
			r.Put("/insurance-policies/{id}", si.UpdateInsurance)
			r.Delete("/insurance-policies/{id}", si.DeleteInsurance)
			r.Post("/insurance-policies/{id}/restore", si.RestoreInsurance)

			// Self-service applicant profile (schema + values; merge-not-blank save).
			r.Get("/me/profile", si.GetMyProfile)
			r.Put("/me/profile", si.SaveMyProfile)
			// The person's profile photo (multipart + binary: hand-mounted, like /documents).
			r.Post("/me/photo", server.handleMyPhotoUpload)
			r.Delete("/me/photo", server.handleMyPhotoDelete)
			r.Get("/me/photo/image", server.handleMyPhotoImage)
			// Bulk mooring inspection writes (#249): Town Admins and assigned Mooring Servicers (#44).
			// Non-admins without an active ServicerAssignmentChecker assignment receive 403.
			r.Post("/moorings/inspections/bulk", si.BulkRecordMooringInspections)
			r.Get("/moorings/{id}/photos", si.ListHolderMooringPhotos)
			r.Get("/moorings/{id}/photos/{photoId}/image", server.handleHolderMooringPhotoImage) // binary: hand-mounted
		})

		// Routes the console shares with the town admin. A town admin or a super user passes the
		// guard; each handler decides the town (a super user names a town by its slug).
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireStaffOrPlatform)
			r.Put("/admin/navigation", si.SaveAdminNavigation)
			r.Get("/admin/table-preferences", si.ListTablePreferences)
			r.Put("/admin/table-preferences/{listKey}", si.SaveTablePreference)
			r.Delete("/admin/table-preferences/{listKey}", si.ResetTablePreference)
			r.Get("/admin/roles", si.ListRoles)
			r.Get("/admin/users", si.ListAdmins)
			r.Post("/admin/users", si.CreateAdmin)
		})

		// Platform console: municipalities, super users, compliance and the tracker. A platform super user
		// only. It does not give town admin access: the town routes need an admin grant.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireSuperAdmin)
			r.Use(platformFeedActor) // console work in a town's Logbook reads as staff, not a resident
			r.Get("/admin/authorities", func(w http.ResponseWriter, req *http.Request) {
				if server.DeploymentSummary != "" {
					w.Header().Set("X-PierKeeper-Deployment", server.DeploymentSummary)
					w.Header().Set("Cache-Control", "private, no-store")
				}
				si.ListAuthorityTowns(w, req)
			})
			r.Get("/admin/authorities/compare", si.CompareAuthorities)
			r.Post("/admin/authorities/activate", si.ActivateAuthority)
			r.Post("/admin/authorities/{slug}/research-again", si.RequestAuthorityResearchAgain)
			r.Get("/admin/authorities/{slug}/sources", si.ListAuthorityTrackedSources)
			r.Get("/admin/authorities/{slug}/research", si.GetAuthorityResearch)
			r.Post("/admin/authorities/{slug}/research/facts", si.AddAuthorityResearchFact)
			r.Put("/admin/authorities/{slug}/research/facts/order", si.ReorderAuthorityResearchFacts)
			r.Post("/admin/authorities/{slug}/research/facts/bulk-approve", si.BulkApproveAuthorityResearchFacts)
			r.Patch("/admin/authorities/{slug}/research/facts/{id}", si.UpdateAuthorityResearchFact)
			r.Post("/admin/authorities/{slug}/research/facts/{id}/decision", si.DecideAuthorityResearchFact)
			r.Post("/admin/authorities/{slug}/research/fields/{id}/decision", si.DecideAuthorityResearchField)
			r.Get("/admin/authorities/{slug}/logo", si.GetAdminAuthorityLogo)
			r.Post("/admin/authorities/{slug}/logo", server.handleAdminUploadAuthorityLogo)
			r.Delete("/admin/authorities/{slug}/logo", si.DeleteAdminAuthorityLogo)
			r.Post("/admin/authorities/{slug}/logo/decision", si.DecideAdminAuthorityLogo)
			r.Get("/admin/authorities/{slug}/logos/{id}/file", server.handleAdminAuthorityLogoFile)
			r.Get("/admin/research/settings", si.GetResearchSettings)
			r.Put("/admin/research/settings", si.UpdateResearchSettings)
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
			r.Put("/admin/towns/{geoid}/website", si.SetTownWebsite)
			// Super users and the compliance section (#10, #266).
			r.Get("/admin/platform/schema/counts", si.GetPlatformSchemaCounts)
			r.Get("/admin/platform/people", si.SearchPlatformPeople)
			r.Put("/admin/platform/people/{id}/super-user", si.SetPlatformSuperUser)
			r.Put("/admin/platform/people/{id}/status", si.SetPlatformAccountStatus)
			r.Post("/admin/platform/people/{id}/password-email", si.SendPlatformPasswordEmail)
			r.Put("/admin/platform/people/{id}/password", si.SetPlatformPassword)
			r.Post("/admin/platform/people/{id}/unlock", si.UnlockPlatformAccount)
			r.Post("/admin/platform/people/{id}/sign-out", si.SignOutPlatformAccount)
			r.Post("/admin/platform/people/{id}/impersonate", si.ImpersonatePlatformPerson)
			r.Post("/admin/platform/people/{id}/two-factor/remove", si.RemovePlatformPersonTwoFactor)
			r.Get("/admin/platform/two-factor", si.ListTownTwoFactorPolicies)
			r.Put("/admin/platform/two-factor/{tenantId}", si.UpdateTownTwoFactorPolicy)
			r.Get("/admin/map-catalogs", si.ListMapCatalogs)
			r.Post("/admin/map-catalogs", si.ApproveMapCatalog)
			r.Delete("/admin/map-catalogs/{id}", si.RemoveMapCatalog)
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
			r.Get("/admin/tracker/charts", si.GetTrackerCharts)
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
			r.Get("/admin/permits/directory", si.ListPermitsDirectory)
			r.Post("/admin/permits/directory/export", server.handleExportPermitsDirectoryCSV)
			r.Get("/admin/permits/pending-count", si.GetPendingPermitNumberCount)
			r.Post("/admin/permits/issue", si.IssuePermit)
			r.Get("/admin/permits/issue/quote", si.QuoteIssuePermit)
			r.Post("/admin/permits/{id}/revoke", si.RevokePermit)
			r.Post("/admin/permits/{id}/refund", si.RefundPermit)
			r.Post("/admin/permits/run-expiration-sweep", si.RunExpirationSweep)
			r.Post("/admin/permits/{id}/assign-number", si.AssignPermitNumber)
			r.Post("/admin/permits/{id}/vessels/{linkId}/approve", si.ApprovePermitVessel)
			r.Post("/admin/permits/{id}/vessels/{linkId}/reject", si.RejectPermitVessel)
			r.Delete("/admin/permits/{id}/vessels/{linkId}", si.RemovePermitVessel)
			// Charges ledger (HM): list, record an offline payment, void.
			r.Get("/admin/accounting/earned", si.GetEarnedReport)
			r.Get("/admin/accounting/owed", si.GetOwedReport)
			// The live activity feed: every interaction in the municipality (admin).
			r.Get("/admin/activity", si.ListActivity)
			r.Post("/admin/activity/export", server.handleExportLogbookCSV) // CSV stream: hand-mounted
			r.Get("/admin/activity/counts", si.GetActivityCounts)
			r.Get("/admin/activity/vessels", si.ListActivityVessels)
			// The people and vessels that staff link with "@" in a staff text (admin).
			r.Get("/admin/record-mentions", si.ListLinkableRecords)
			r.Post("/admin/record-mentions", si.SaveRecordMention)
			r.Post("/admin/record-mentions/find", si.FindRecordMentions)
			// Staff harbor log entries, incidents, evidence, custody, filed reports, and cross-municipality shares (admin).
			r.Get("/admin/log-entries", si.ListLogEntries)
			r.Post("/admin/log-entries", si.CreateLogEntry)
			r.Post("/admin/log-entries/with-evidence", server.handleCreateLogEntryWithEvidence)
			r.Get("/admin/log-entries/{id}", si.GetLogEntry)
			r.Patch("/admin/log-entries/{id}", si.UpdateLogEntry)
			r.Post("/admin/log-entries/{id}/correct", si.CorrectLogEntry)
			r.Post("/admin/log-entries/{id}/evidence", server.handleUploadLogEntryEvidence)
			r.Get("/admin/log-entries/{id}/evidence/{attachmentId}/file", server.handleDownloadLogEntryEvidence)
			r.Get("/admin/incidents", si.ListIncidents)
			r.Post("/admin/incidents", si.CreateIncident)
			r.Get("/admin/incidents/share-targets", si.ListIncidentShareTargets)
			r.Get("/admin/incidents/shared", si.ListSharedIncidentReports)
			r.Get("/admin/incidents/shared/{shareId}", si.GetSharedIncidentReport)
			r.Get("/admin/incidents/shared/{shareId}/evidence/{attachmentId}/file", server.handleDownloadSharedIncidentEvidence)
			r.Get("/admin/incidents/{id}", si.GetIncident)
			r.Patch("/admin/incidents/{id}", si.UpdateIncident)
			r.Post("/admin/incidents/{id}/entries", si.LinkIncidentEntries)
			r.Delete("/admin/incidents/{id}/entries/{entryId}", si.UnlinkIncidentEntry)
			r.Post("/admin/incidents/{id}/evidence", server.handleUploadIncidentEvidence)
			r.Get("/admin/incidents/{id}/evidence/{attachmentId}/file", server.handleDownloadIncidentEvidence)
			r.Post("/admin/incidents/{id}/custody", si.RecordIncidentCustodyTransfer)
			r.Post("/admin/incidents/{id}/reports", si.FileIncidentReport)
			r.Post("/admin/incidents/{id}/reports/{reportId}/shares", si.CreateIncidentReportShare)
			r.Post("/admin/incidents/{id}/shares/{shareId}/revoke", si.RevokeIncidentReportShare)
			r.Get("/admin/charges", si.ListCharges)
			r.Post("/admin/charges/export", server.handleExportChargesCSV) // CSV stream: hand-mounted
			r.Post("/admin/charges/{id}/record-payment", si.RecordChargePayment)
			r.Post("/admin/charges/{id}/void", si.VoidCharge)
			// Invoices (HM): list, manual create, resend email, void, invoice-level payment.
			r.Get("/admin/invoices", si.ListInvoices)
			r.Post("/admin/invoices/export", server.handleExportInvoicesCSV) // CSV stream: hand-mounted
			r.Post("/admin/invoices", si.CreateInvoice)
			r.Post("/admin/invoices/{id}/resend", si.ResendInvoice)
			r.Post("/admin/invoices/send-open", si.SendOpenInvoices)
			r.Post("/admin/invoices/send-selected/preview", si.PreviewSelectedInvoices)
			r.Post("/admin/invoices/send-selected", si.SendSelectedInvoices)
			r.Post("/admin/invoices/{id}/void", si.VoidInvoice)
			r.Post("/admin/invoices/{id}/record-payment", si.RecordInvoicePayment)
			r.Post("/admin/payments/{id}/refund", si.RefundPayment)
			// Products and counter sales: the catalog and accounts need an admin; recording a
			// sale needs the sales.record permission.
			r.Get("/admin/products", si.ListProducts)
			r.Post("/admin/products", si.CreateProduct)
			r.Put("/admin/products/{id}", si.UpdateProduct)
			r.Delete("/admin/products/{id}", si.DeleteProduct)
			r.Post("/admin/products/{id}/restore", si.RestoreProduct)
			r.With(auth.RequirePermission(auth.PermissionRecordSales)).Post("/admin/sales", si.RecordSale)
			r.Post("/admin/sales/bill-accounts", si.BillAccounts)
			r.Get("/admin/people/directory", si.ListPeopleDirectory)
			r.Post("/admin/people/directory/export", server.handleExportPeopleDirectoryCSV)
			r.Post("/admin/people", si.CreatePerson)
			r.Get("/admin/organizations/lookup", si.LookupGlobalOrganizations)
			r.Put("/admin/users/{id}/contact", si.SetPersonContact)
			r.Post("/admin/users/{id}/invite", si.InviteAdminUser)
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
			r.Get("/admin/two-factor/policy", si.GetTwoFactorPolicy)
			r.Put("/admin/two-factor/policy", si.UpdateTwoFactorPolicy)
			r.Get("/admin/schema/counts", si.GetSchemaCounts)
			r.Get("/admin/waitlist/settings", si.GetPublicWaitlistSettings)
			r.Put("/admin/waitlist/settings", si.UpdatePublicWaitlistSettings)
			r.Get("/admin/waitlist", si.GetWaitlist)
			r.Get("/admin/waitlist/directory", si.ListWaitlistDirectory)
			r.Post("/admin/waitlist/directory/export", server.handleExportWaitlistDirectoryCSV)
			r.Put("/admin/applications/{id}/public-waitlist", si.SetPublicWaitlistDetails)
			r.Post("/admin/applications/{id}/waitlist", si.WaitlistApplication)
			r.Post("/admin/applications/{id}/offer", si.OfferApplication)
			r.Post("/admin/permit-types/{id}/offer-next", si.OfferNextWaitlisted)
			r.Get("/admin/inventory", si.ListInventoryRoots)
			r.Post("/admin/inventory", si.CreateInventoryRoot)
			r.Get("/admin/inventory/archived", si.ListArchivedInventoryNodes)
			r.Post("/admin/inventory/import", si.ImportInventory)
			r.Get("/admin/inventory/by-slug/{slug}", si.GetInventoryTreeBySlug)
			r.Get("/admin/inventory/{rootId}", si.GetInventoryTree)
			r.Get("/admin/inventory/{rootId}/records", si.ListInventoryRecords)
			r.Post("/admin/inventory/{rootId}/records/export", server.handleExportInventoryRecordsCSV)
			r.Put("/admin/inventory/{rootId}/traits", si.SaveInventoryTraits)
			r.Post("/admin/inventory/nodes", si.CreateInventoryNode)
			r.Post("/admin/inventory/nodes/bulk", si.BulkCreateInventoryUnits)
			r.Post("/admin/inventory/nodes/{id}/duplicate", si.DuplicateInventoryNode)
			r.Post("/admin/inventory/nodes/{id}/permit-types", si.LinkInventoryPermitType)
			r.Delete("/admin/inventory/nodes/{id}/permit-types/{permitTypeId}", si.UnlinkInventoryPermitType)
			r.Patch("/admin/inventory/nodes/{id}", si.UpdateInventoryNode)
			r.Delete("/admin/inventory/nodes/{id}", si.DeleteInventoryNode)
			r.Post("/admin/inventory/nodes/{id}/restore", si.RestoreInventoryNode)
			r.Post("/admin/inventory/nodes/{id}/photos", server.handleUploadInventoryNodePhoto)
			r.Get("/admin/inventory/nodes/{id}/photos", si.ListAdminInventoryNodePhotos)
			r.Get("/admin/inventory/nodes/{id}/detail", si.GetInventoryPlaceDetail)
			r.Patch("/admin/inventory/photos/{photoId}", si.UpdateInventoryPhoto)
			r.Delete("/admin/inventory/photos/{photoId}", si.DeleteInventoryPhoto)
			r.Post("/admin/inventory/photos/{photoId}/restore", si.RestoreInventoryPhoto)
			r.Get("/admin/inventory/photos/{photoId}/image", server.handleGetAdminInventoryPhotoImage)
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
			r.Get("/admin/vessels/directory", si.ListVesselsDirectory)
			r.Post("/admin/vessels/directory/export", server.handleExportVesselsDirectoryCSV)
			r.Get("/admin/vessels", si.ListAdminVessels)
			r.Post("/admin/vessels", si.CreateAdminVessel)
			r.Get("/admin/users/{id}/documents", si.GetAdminUserDocuments)
			r.Post("/admin/users/{id}/documents", server.handleAdminCustomerDocumentUpload)
			r.Get("/admin/vessels/{id}", si.GetAdminVessel)
			r.Get("/admin/vessels/{id}/documents", si.GetAdminVesselDocuments)
			r.Get("/admin/evidence", si.ListAdminEvidence)
			r.Post("/admin/evidence", si.CreateAdminEvidence)
			r.Get("/admin/evidence/{id}", si.GetAdminEvidence)
			r.Patch("/admin/evidence/{id}", si.UpdateAdminEvidence)
			r.Post("/admin/evidence/{id}/check", si.CheckAdminEvidence)
			r.Post("/admin/evidence/{id}/replace", si.ReplaceAdminEvidence)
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
			r.Post("/admin/vessels/{id}/photos/{photoId}/restore", si.RestoreAdminVesselPhoto)
			r.Get("/admin/vessels/{id}/photos/{photoId}/image", server.handleAdminVesselPhotoImage) // binary: hand-mounted
			// The vessel conversation with the owner + the vessel timeline (admin).
			r.Get("/admin/vessels/{id}/messages", si.GetAdminVesselThread)
			r.Post("/admin/vessels/{id}/messages", si.SendAdminVesselMessage)
			r.Post("/admin/vessels/{id}/messages/read", si.MarkAdminVesselThreadRead)
			r.Get("/admin/vessels/{id}/timeline", si.GetAdminVesselTimeline)
			r.Get("/admin/vessels/{id}/records", si.GetAdminVesselRecords)
			r.Get("/admin/vessels/{id}/tender-links", si.ListAdminVesselTenderLinks)
			r.Post("/admin/vessels/{id}/tender-links", si.CreateAdminVesselTenderLink)
			r.Post("/admin/vessels/{id}/tender-links/{linkId}/end", si.EndAdminVesselTenderLink)
			// The admin inbox: every resident conversation here (no permission needed).
			r.Get("/admin/inbox", si.ListAdminInbox)
			r.Get("/admin/inbox/count", si.GetAdminInboxCount)
			r.Get("/admin/users/{id}/thread", si.GetAdminUserThread)
			r.Post("/admin/users/{id}/thread/messages", si.SendAdminUserMessage)
			r.Post("/admin/users/{id}/thread/read", si.MarkAdminUserThreadRead)

			// Applicant profile-field schema configurator (admin).
			r.Get("/admin/profile-fields", si.GetProfileSchema)
			r.Put("/admin/profile-fields", si.SaveProfileSchema)

			// Harbor geometry editing (tenant admins).
			r.Put("/admin/harbor/settings", si.PutHarborSettings)
			r.Get("/admin/harbors", si.ListHarbors)
			r.Post("/admin/harbors", si.CreateHarbor)
			r.Put("/admin/harbors/{id}", si.UpdateHarbor)
			r.Delete("/admin/harbors/{id}", si.DeleteHarbor)
			r.Post("/admin/harbors/{id}/restore", si.RestoreHarbor)
			r.Get("/admin/harbor/users", si.ListHarborUsers)
			// Depth survey: GET/DELETE/archive/restore via the strict handlers; the POST upload is hand-mounted
			// (multipart) — the generated strict UploadDepthSurvey is intentionally NOT mounted.
			r.Get("/admin/depth-survey", si.GetDepthSurvey)
			r.Get("/admin/depth-survey/archived", si.ListArchivedDepthSurveys)
			r.Post("/admin/depth-survey/{id}/restore", si.RestoreDepthSurvey)
			r.Post("/admin/depth-survey", server.handleDepthSurveyUpload)
			r.Delete("/admin/depth-survey", si.DeleteDepthSurvey)
			// Sonar imagery survey: GET/DELETE/archive/restore + the job-status poll via the strict handlers; the
			// POST upload is hand-mounted (multipart, streams to staging + enqueues an async
			// windowed ingest) — the generated strict UploadSonarSurvey is NOT mounted.
			r.Get("/admin/sonar-survey", si.GetSonarSurvey)
			r.Get("/admin/sonar-survey/archived", si.ListArchivedSonarSurveys)
			r.Post("/admin/sonar-survey/{id}/restore", si.RestoreSonarSurvey)
			r.Get("/admin/sonar-survey/job", si.GetSonarJob)
			r.Post("/admin/sonar-survey", server.handleSonarSurveyUpload)
			r.Delete("/admin/sonar-survey", si.DeleteSonarSurvey)
			// Survey display layers (eelgrass / mooring blocks): import/read/remove/archive/restore a GeoJSON layer.
			r.Get("/admin/survey-layers/archived", si.ListArchivedSurveyLayers)
			r.Post("/admin/survey-layer/{kind}", si.ImportSurveyLayer)
			r.Get("/admin/survey-layer/{kind}", si.GetSurveyLayer)
			r.Delete("/admin/survey-layer/{kind}", si.DeleteSurveyLayer)
			r.Post("/admin/survey-layer/{kind}/restore", si.RestoreSurveyLayer)
			// Layers of the approved public data catalogs that this map offers.
			r.Get("/admin/catalog-layers", si.ListCatalogLayers)
			r.Put("/admin/catalog-layers/{catalogId}/{layerId}", si.ChooseCatalogLayer)
			r.Get("/admin/restricted-areas", si.ListRestrictedAreas)
			r.Post("/admin/restricted-areas", si.CreateRestrictedArea)
			r.Put("/admin/restricted-areas/{id}", si.UpdateRestrictedArea)
			r.Delete("/admin/restricted-areas/{id}", si.DeleteRestrictedArea)
			r.Post("/admin/restricted-areas/{id}/restore", si.RestoreRestrictedArea)
			r.Get("/admin/mooring-field-definitions", si.ListMooringFieldDefinitions)
			r.Post("/admin/mooring-field-definitions", si.CreateMooringFieldDefinition)
			r.Put("/admin/mooring-field-definitions/{id}", si.UpdateMooringFieldDefinition)
			r.Get("/admin/mooring-fields", si.ListMooringFields)
			r.Post("/admin/mooring-fields", si.CreateMooringField)
			r.Put("/admin/mooring-fields/{id}", si.UpdateMooringField)
			r.Delete("/admin/mooring-fields/{id}", si.DeleteMooringField)
			r.Post("/admin/mooring-fields/{id}/restore", si.RestoreMooringField)
			r.Get("/admin/moorings", si.ListMoorings)
			r.Post("/admin/moorings", si.CreateMooring)
			r.Get("/admin/moorings/directory", si.ListMooringsDirectory)
			r.Post("/admin/moorings/directory/export", server.handleExportMooringsDirectoryCSV)
			r.Get("/admin/moorings/directory/map", si.ListMooringsDirectoryMap)
			r.Get("/admin/areas/directory", si.ListAreasDirectory)
			r.Post("/admin/areas/directory/export", server.handleExportAreasDirectoryCSV) // CSV stream: hand-mounted
			r.Get("/admin/areas/directory/map", si.ListAreasDirectoryMap)
			r.Get("/admin/areas/{kind}/{id}/detail", si.GetAreaDetail)
			r.Post("/admin/moorings/inspections/bulk", si.BulkCreateMooringInspections)
			r.Get("/admin/moorings/{id}", si.GetMooring)
			r.Put("/admin/moorings/{id}", si.UpdateMooring)
			r.Delete("/admin/moorings/{id}", si.DeleteMooring)
			r.Post("/admin/moorings/{id}/restore", si.RestoreMooring)
			r.Get("/admin/moorings/{id}/tenures", si.ListMooringTenures)
			r.Get("/admin/moorings/{id}/inspections", si.ListMooringInspections)
			r.Post("/admin/moorings/{id}/inspections", si.CreateMooringInspection)
			r.Post("/admin/moorings/{id}/inspections/{inspectionId}/correct", si.CorrectMooringInspection)
			r.Get("/admin/moorings/{id}/position-checks", si.ListMooringPositionChecks)
			r.Post("/admin/moorings/{id}/position-checks", si.CreateMooringPositionCheck)
			r.Get("/admin/moorings/{id}/photos", si.ListAdminMooringPhotos)
			r.Post("/admin/moorings/{id}/photos", server.handleAdminMooringPhotoUpload) // multipart: hand-mounted
			r.Patch("/admin/moorings/{id}/photos/{photoId}", si.UpdateAdminMooringPhoto)
			r.Delete("/admin/moorings/{id}/photos/{photoId}", si.DeleteAdminMooringPhoto)
			r.Post("/admin/moorings/{id}/photos/{photoId}/restore", si.RestoreAdminMooringPhoto)
			r.Get("/admin/moorings/{id}/photos/{photoId}/image", server.handleAdminMooringPhotoImage) // binary: hand-mounted
			r.Get("/admin/structures", si.ListStructures)
			r.Post("/admin/structures", si.CreateStructure)
			r.Put("/admin/structures/{id}", si.UpdateStructure)
			r.Delete("/admin/structures/{id}", si.DeleteStructure)
			r.Post("/admin/structures/{id}/restore", si.RestoreStructure)
			r.Get("/admin/patons", si.ListPatons)
			r.Post("/admin/patons", si.CreatePaton)
			r.Get("/admin/patons/{id}", si.GetPaton)
			r.Put("/admin/patons/{id}", si.UpdatePaton)
			r.Delete("/admin/patons/{id}", si.DeletePaton)
			r.Post("/admin/patons/{id}/restore", si.RestorePaton)
			r.Get("/admin/patons/{id}/photos", si.ListPatonPhotos)
			r.Post("/admin/patons/{id}/checks", si.RecordPatonCheck)
			r.Post("/admin/patons/{id}/checks/{checkId}/photos", server.handlePatonCheckPhotoUpload)               // multipart: hand-mounted
			r.Get("/admin/patons/{id}/checks/{checkId}/photos/{photoId}/image", server.handlePatonCheckPhotoImage) // binary: hand-mounted
			r.Delete("/admin/patons/{id}/checks/{checkId}/photos/{photoId}", si.DeletePatonCheckPhoto)
			r.Post("/admin/patons/{id}/checks/{checkId}/photos/{photoId}/restore", si.RestorePatonCheckPhoto)
			r.Get("/admin/patons/{id}/cg-2554", si.GetPatonCg2554)

			// Finance setup: GL-code registry + convenience-fee settings + Stripe
			// Connect onboarding (tenant admins).
			r.Get("/admin/gl-codes", si.ListGLCodes)
			r.Post("/admin/gl-codes", si.CreateGLCode)
			r.Put("/admin/gl-codes/{id}", si.UpdateGLCode)
			r.Delete("/admin/gl-codes/{id}", si.DeleteGLCode)
			r.Post("/admin/gl-codes/{id}/restore", si.RestoreGLCode)
			r.Get("/admin/finance-settings", si.GetFinanceSettings)
			r.Put("/admin/finance-settings", si.SaveFinanceSettings)
			r.Get("/admin/finance/status", si.GetFinanceStatus)
			r.With(noStore).Post("/admin/finance/connect", si.ConnectFinance)
			r.Post("/admin/finance/disconnect", si.DisconnectFinance)
			r.Post("/admin/finance/bank-payments", si.RequestBankPayments)

			// Permit types: the tenant's catalog of what it issues/charges for (admin).
			r.Get("/admin/permit-types", si.ListPermitTypes)
			r.Get("/admin/permit-types/fee-sheet-template", server.handleFeeSheetTemplate)
			r.Post("/admin/permit-types/fee-sheet/preview", server.handleFeeSheetPreview)
			r.Post("/admin/permit-types/fee-sheet/commit", si.CommitPermitTypeFeeSheet)
			r.Get("/admin/permit-types/by-slug/{slug}", si.GetPermitTypeBySlug)
			r.Post("/admin/permit-types", si.CreatePermitType)
			r.Put("/admin/permit-types/{id}", si.UpdatePermitType)
			r.Delete("/admin/permit-types/{id}", si.DeletePermitType)
			r.Post("/admin/permit-types/{id}/restore", si.RestorePermitType)

			// Vessel types: the tenant's vessel-type configurator (admin).
			r.Get("/admin/vessel-types", si.ListAdminVesselTypes)
			r.Get("/admin/vessel-types/by-slug/{slug}", si.GetAdminVesselType)
			r.Post("/admin/vessel-types", si.CreateVesselType)
			r.Put("/admin/vessel-types/{id}", si.UpdateVesselType)
			r.Delete("/admin/vessel-types/{id}", si.DeleteVesselType)
			r.Post("/admin/vessel-types/{id}/restore", si.RestoreVesselType)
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
