package handlers

import (
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
)

// Router builds the complete HTTP & WebSocket Chi router for Kind Mate Care.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.Recoverer)
	r.Use(middleware.CORS)

	// Static uploads directory
	_ = os.MkdirAll(s.Cfg.UploadDir, 0o755)
	fileServer := http.StripPrefix("/uploads/", http.FileServer(http.Dir(s.Cfg.UploadDir)))
	r.Handle("/uploads/*", fileServer)

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": "kind-mate-care-api"})
	})

	r.Route("/api/v1", func(api chi.Router) {
		// Public endpoints (Auth, Legal, Help, Packages)
		api.Get("/legal", s.GetLegalInfo)
		api.Get("/help", s.GetHelpCenter)
		api.Get("/packages", s.ListPackages)
		api.Get("/quote", s.CalculateQuote)

		api.Post("/auth/register", s.Register)
		api.Post("/auth/login", s.Login)
		api.Post("/auth/google", s.GoogleAuth)
		api.Post("/auth/recover", s.RecoverAccount)

		// Protected endpoints
		api.Group(func(auth chi.Router) {
			auth.Use(middleware.AuthRequired(s.DB, s.Cfg.JWTSecret, s.Cfg.InactivityDays))

			// WebSocket real-time channel
			auth.Get("/ws", func(w http.ResponseWriter, r *http.Request) {
				s.Hub.ServeWS(w, r, middleware.UserID(r))
			})

			// Common profile & uploads
			auth.Post("/auth/logout", s.Logout)
			auth.Get("/me", s.GetMe)
			auth.Put("/me", s.UpdateProfile)
			auth.Post("/me/identity", s.SubmitIdentity)
			auth.Post("/uploads", s.UploadFile)

			// Nurses discovery
			auth.Get("/nurses", s.ListVerifiedNurses)

			// Reusable Encrypted Medical Records (Pasien)
			auth.With(middleware.RequireRoles(models.RolePasien, models.RoleSuperAdmin)).Get("/medical-records", s.ListMedicalRecords)
			auth.With(middleware.RequireRoles(models.RolePasien, models.RoleSuperAdmin)).Post("/medical-records", s.SaveMedicalRecord)
			auth.With(middleware.RequireRoles(models.RolePasien, models.RoleSuperAdmin)).Delete("/medical-records/{id}", s.DeleteMedicalRecord)

			// Bookings & Payments
			auth.Get("/bookings", s.ListMyBookings)
			auth.Post("/bookings", s.CreateBooking) // strictly enforces role == pasien inside handler (FR-25)
			auth.Get("/bookings/{id}", s.GetBooking)
			auth.With(middleware.RequireRoles(models.RolePasien)).Post("/bookings/{id}/reassign", s.ReassignNurse)
			auth.With(middleware.RequireRoles(models.RolePasien)).Post("/bookings/{id}/pay", s.PayBooking)
			auth.Post("/bookings/{id}/cancel", s.CancelBooking)
			auth.With(middleware.RequireRoles(models.RolePasien)).Post("/bookings/{id}/rating", s.SubmitRating)

			// Chat (FR-34, FR-37, FR-55, FR-56, FR-57)
			auth.Get("/bookings/{id}/messages", s.GetBookingMessages)
			auth.Post("/bookings/{id}/messages", s.SendBookingMessage)

			// Care Logbook & Emergency (Section 1.2, FR-78, FR-79)
			auth.Get("/bookings/{id}/logs", s.ListCareLogs)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Post("/bookings/{id}/logs", s.CreateCareLog)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Post("/bookings/{id}/emergency", s.TriggerEmergency)

			// Nurse workflows (FR-14, FR-38..43, FR-58..61)
			auth.With(middleware.RequireRoles(models.RolePerawat, models.RoleSuperAdmin)).Post("/nurse/credentials", s.UploadNurseCredentials)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Put("/nurse/availability", s.UpdateNurseAvailability)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Post("/bookings/{id}/respond", s.NurseRespondBooking)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Post("/bookings/{id}/status", s.NurseUpdateServiceStatus)
			auth.With(middleware.RequireRoles(models.RolePerawat, models.RoleSuperAdmin)).Get("/nurse/wallet", s.GetWallet)
			auth.With(middleware.RequireRoles(models.RolePerawat)).Post("/nurse/wallet/withdraw", s.WithdrawSaldo)

			// Articles, Notifications, Support
			auth.Get("/articles", s.ListArticles)
			auth.Get("/articles/{id}", s.GetArticle)
			auth.Post("/articles/{id}/like", s.ToggleArticleLike)
			auth.Post("/articles/{id}/comments", s.AddArticleComment)

			auth.Get("/notifications", s.ListNotifications)
			auth.Post("/notifications/{id}/read", s.MarkNotificationsRead)

			auth.Get("/support/tickets", s.ListSupportTickets)
			auth.Post("/support/tickets", s.CreateSupportTicket)

			// Admin & Superadmin Back-Office + BI (FR-05..12, FR-15, FR-44..46, FR-62..65)
			auth.Route("/admin", func(admin chi.Router) {
				admin.Use(middleware.RequireRoles(models.RoleAdmin, models.RoleSuperAdmin))

				admin.Get("/stats", s.AdminDashboardStats)
				admin.Get("/users", s.AdminListUsers)
				admin.Post("/users", s.AdminCreateUser)
				admin.Put("/users/{id}", s.AdminUpdateUser)
				admin.Delete("/users/{id}", s.AdminDeleteUser)
				admin.Post("/users/{id}/verify", s.AdminVerifyUser)

				admin.Post("/articles", s.AdminCreateArticle)
				admin.Post("/support/tickets/{id}/reply", s.AdminReplyTicket)

				admin.Get("/emergencies", s.AdminListEmergencies)
				admin.Post("/emergencies/{id}/resolve", s.AdminResolveEmergency)

				admin.Put("/company", s.AdminUpdateCompanyProfile)
				admin.Get("/logs", s.AdminAuditLogs)
			})
		})
	})

	return r
}
