package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/crypto"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
)

// AdminDashboardStats returns financial, operational, and BI metrics (FR-44, Section 1.2 Executive View).
func (s *Server) AdminDashboardStats(w http.ResponseWriter, r *http.Request) {
	var totalIncome, totalPayout, totalRefund float64
	_ = s.DB.QueryRow(`SELECT COALESCE(SUM(amount),0) FROM company_ledger WHERE entry_type = 'income'`).Scan(&totalIncome)
	_ = s.DB.QueryRow(`SELECT COALESCE(SUM(ABS(amount)),0) FROM company_ledger WHERE entry_type = 'nurse_payout'`).Scan(&totalPayout)
	_ = s.DB.QueryRow(`SELECT COALESCE(SUM(ABS(amount)),0) FROM company_ledger WHERE entry_type = 'refund'`).Scan(&totalRefund)

	companyBalance := totalIncome - totalPayout - totalRefund

	var totalUsers, totalNurses, verifiedNurses, pendingNurses, totalPatients, totalBookings, activeBookings, openTickets, openEmergencies int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&totalUsers)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM nurses`).Scan(&totalNurses)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM nurses WHERE status_verifikasi = 'verified'`).Scan(&verifiedNurses)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM nurses WHERE status_verifikasi = 'pending'`).Scan(&pendingNurses)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM patients`).Scan(&totalPatients)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM bookings`).Scan(&totalBookings)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM bookings WHERE status IN ('pending_nurse','accepted','paid','on_the_way','in_progress')`).Scan(&activeBookings)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM support_tickets WHERE status != 'resolved'`).Scan(&openTickets)
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM emergency_alerts WHERE status != 'resolved'`).Scan(&openEmergencies)

	var avgRating float64
	_ = s.DB.QueryRow(`SELECT COALESCE(ROUND(AVG(rating_avg), 2), 0) FROM nurses WHERE rating_count > 0`).Scan(&avgRating)

	// Package demand breakdown (BI)
	pkgRows, _ := s.DB.Query(`
		SELECT sp.name, sp.category, COUNT(b.pemesanan_id) as cnt, COALESCE(SUM(b.total_biaya), 0) as rev
		FROM service_packages sp
		LEFT JOIN bookings b ON b.package_id = sp.package_id AND b.status != 'cancelled'
		GROUP BY sp.package_id ORDER BY cnt DESC`)
	packageStats := []map[string]any{}
	if pkgRows != nil {
		defer pkgRows.Close()
		for pkgRows.Next() {
			var name, cat string
			var cnt int
			var rev float64
			if pkgRows.Scan(&name, &cat, &cnt, &rev) == nil {
				packageStats = append(packageStats, map[string]any{
					"name":     name,
					"category": cat,
					"orders":   cnt,
					"revenue":  rev,
				})
			}
		}
	}

	// Financial ledger recent entries
	ledgerRows, _ := s.DB.Query(`SELECT ledger_id, booking_id, entry_type, amount, description, created_at FROM company_ledger ORDER BY ledger_id DESC LIMIT 20`)
	ledger := []map[string]any{}
	if ledgerRows != nil {
		defer ledgerRows.Close()
		for ledgerRows.Next() {
			var lid int64
			var bid *int64
			var etype, desc, created string
			var amt float64
			if ledgerRows.Scan(&lid, &bid, &etype, &amt, &desc, &created) == nil {
				ledger = append(ledger, map[string]any{
					"ledger_id":   lid,
					"booking_id":  bid,
					"entry_type":  etype,
					"amount":      amt,
					"description": desc,
					"created_at":  created,
				})
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total_income":     totalIncome,
		"total_payout":     totalPayout,
		"total_refund":     totalRefund,
		"company_balance":  companyBalance,
		"total_users":      totalUsers,
		"total_nurses":     totalNurses,
		"verified_nurses":  verifiedNurses,
		"pending_nurses":   pendingNurses,
		"total_patients":   totalPatients,
		"total_bookings":   totalBookings,
		"active_bookings":  activeBookings,
		"open_tickets":     openTickets,
		"open_emergencies": openEmergencies,
		"avg_nurse_rating": avgRating,
		"package_stats":    packageStats,
		"recent_ledger":    ledger,
		"company_profile":  s.getCompanyPolicy(),
	})
}

// AdminListUsers lists, searches, and filters users by role (FR-05, FR-10, FR-11).
func (s *Server) AdminListUsers(w http.ResponseWriter, r *http.Request) {
	roleFilter := strings.TrimSpace(r.URL.Query().Get("role"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))

	query := `SELECT user_id FROM users WHERE 1=1`
	var args []any
	if roleFilter != "" && roleFilter != "all" {
		query += ` AND role = ?`
		args = append(args, roleFilter)
	}
	if q != "" {
		like := "%" + q + "%"
		query += ` AND (nama LIKE ? OR email LIKE ? OR phone LIKE ? OR identity_text LIKE ?)`
		args = append(args, like, like, like, like)
	}
	query += ` ORDER BY user_id DESC`

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat data pengguna.")
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	users := make([]*models.User, 0, len(ids))
	for _, id := range ids {
		if u, err := s.loadUserByID(id); err == nil {
			users = append(users, u)
		}
	}
	writeJSON(w, http.StatusOK, users)
}

// AdminCreateUser creates a user of any role (FR-06, FR-65).
func (s *Server) AdminCreateUser(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	actorRole := middleware.UserRole(r)
	var req struct {
		Nama     string `json:"nama"`
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Password string `json:"password"`
		Role     string `json:"role"`
		Alamat   string `json:"alamat"`
		NoKTP    string `json:"no_ktp"`
		NoKK     string `json:"no_kk"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data pengguna tidak valid.")
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Nama == "" || req.Email == "" || len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "Nama, email, dan kata sandi (min. 6 karakter) wajib diisi.")
		return
	}
	if req.Role == models.RoleSuperAdmin && actorRole != models.RoleSuperAdmin {
		writeError(w, http.StatusForbidden, "Hanya Superadmin yang dapat menambahkan akun Superadmin.")
		return
	}
	if req.Role != models.RolePasien && req.Role != models.RolePerawat && req.Role != models.RoleAdmin && req.Role != models.RoleSuperAdmin {
		writeError(w, http.StatusBadRequest, "Peran pengguna tidak valid.")
		return
	}

	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengenkripsi kata sandi.")
		return
	}

	now := models.NowRFC3339()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memulai transaksi.")
		return
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		INSERT INTO users (nama, email, phone, password_hash, role, status_akun, identity_text, identity_verified, terms_accepted_at, last_active_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, 'verified', ?, ?, ?, ?)`,
		strings.TrimSpace(req.Nama), req.Email, strings.TrimSpace(req.Phone), hash, req.Role, strings.TrimSpace(req.NoKTP), now, now, now, now)
	if err != nil {
		writeError(w, http.StatusConflict, "Email sudah terdaftar.")
		return
	}
	uid, _ := res.LastInsertId()

	switch req.Role {
	case models.RolePasien:
		_, _ = tx.Exec(`INSERT INTO patients (user_id, alamat) VALUES (?, ?)`, uid, strings.TrimSpace(req.Alamat))
	case models.RolePerawat:
		_, _ = tx.Exec(`INSERT INTO nurses (user_id, status_verifikasi, base_address) VALUES (?, 'pending', ?)`, uid, strings.TrimSpace(req.Alamat))
		_, _ = tx.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 0, ?)`, uid, now)
	case models.RoleAdmin, models.RoleSuperAdmin:
		kkEnc, _ := crypto.EncryptPHI(req.NoKK, s.Cfg.PHIEncryptionKey)
		ktpEnc, _ := crypto.EncryptPHI(req.NoKTP, s.Cfg.PHIEncryptionKey)
		_, _ = tx.Exec(`INSERT INTO admin_profiles (user_id, no_kk_enc, no_ktp_enc, alamat, verified_at) VALUES (?, ?, ?, ?, ?)`,
			uid, kkEnc, ktpEnc, strings.TrimSpace(req.Alamat), now)
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan pengguna baru.")
		return
	}
	s.logAudit(actorID, "user", fmt.Sprintf("%d", uid), "admin_create_user", "", req.Email+" ("+req.Role+")")
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusCreated, user)
}

// AdminUpdateUser updates user info, role, or account activation status (FR-07, FR-09, FR-12).
func (s *Server) AdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	actorRole := middleware.UserRole(r)
	uid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	existing, err := s.loadUserByID(uid)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pengguna tidak ditemukan.")
		return
	}
	if existing.Role == models.RoleSuperAdmin && actorRole != models.RoleSuperAdmin {
		writeError(w, http.StatusForbidden, "Hanya Superadmin yang dapat mengubah akun Superadmin.")
		return
	}

	var req struct {
		Nama       string `json:"nama"`
		Phone      string `json:"phone"`
		StatusAkun string `json:"status_akun"` // active | inactive | suspended
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}

	nama := strings.TrimSpace(req.Nama)
	if nama == "" {
		nama = existing.Nama
	}
	phone := strings.TrimSpace(req.Phone)
	if phone == "" {
		phone = existing.Phone
	}
	status := req.StatusAkun
	if status == "" {
		status = existing.StatusAkun
	}

	_, err = s.DB.Exec(`UPDATE users SET nama = ?, phone = ?, status_akun = ?, updated_at = ? WHERE user_id = ?`,
		nama, phone, status, models.NowRFC3339(), uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui pengguna.")
		return
	}
	s.logAudit(actorID, "user", fmt.Sprintf("%d", uid), "admin_update_user", existing.StatusAkun, status)
	updated, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, updated)
}

// AdminDeleteUser removes a user account (FR-08, FR-12).
func (s *Server) AdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	actorRole := middleware.UserRole(r)
	uid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if uid == actorID {
		writeError(w, http.StatusBadRequest, "Anda tidak dapat menghapus akun sendiri.")
		return
	}
	existing, err := s.loadUserByID(uid)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pengguna tidak ditemukan.")
		return
	}
	if existing.Role == models.RoleSuperAdmin && actorRole != models.RoleSuperAdmin {
		writeError(w, http.StatusForbidden, "Hanya Superadmin yang dapat menghapus akun Superadmin.")
		return
	}

	if _, err := s.DB.Exec(`DELETE FROM users WHERE user_id = ?`, uid); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menghapus pengguna.")
		return
	}
	s.logAudit(actorID, "user", fmt.Sprintf("%d", uid), "admin_delete_user", existing.Email, "deleted")
	writeJSON(w, http.StatusOK, map[string]string{"message": "Pengguna berhasil dihapus."})
}

// AdminVerifyUser verifies nurse STR/SIPP credentials or patient identity documents (FR-15, FR-16, FR-64).
func (s *Server) AdminVerifyUser(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	uid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Status string `json:"status"` // verified | rejected
		Note   string `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil || (req.Status != "verified" && req.Status != "rejected") {
		writeError(w, http.StatusBadRequest, "Status verifikasi harus verified atau rejected.")
		return
	}

	u, err := s.loadUserByID(uid)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pengguna tidak ditemukan.")
		return
	}

	now := models.NowRFC3339()
	_, _ = s.DB.Exec(`UPDATE users SET identity_verified = ?, status_akun = 'active', updated_at = ? WHERE user_id = ?`, req.Status, now, uid)
	if u.Role == models.RolePerawat {
		_, _ = s.DB.Exec(`UPDATE nurses SET status_verifikasi = ?, verification_note = ? WHERE user_id = ?`, req.Status, strings.TrimSpace(req.Note), uid)
	}

	notifTitle := "Verifikasi Akun Disetujui"
	notifBody := "Dokumen kredensial Anda telah diverifikasi oleh Admin. Anda kini siap menerima layanan."
	if req.Status == "rejected" {
		notifTitle = "Verifikasi Akun Ditolak"
		notifBody = "Dokumen perlu diperbaiki: " + req.Note
	}
	s.notifyUser(uid, notifTitle, notifBody, "verification", uid)
	s.logAudit(actorID, "verification", fmt.Sprintf("%d", uid), "verify_"+u.Role, "", req.Status+": "+req.Note)

	updated, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, updated)
}

// AdminCreateArticle allows admin/superadmin to publish educational health articles (FR-63).
func (s *Server) AdminCreateArticle(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		Judul      string `json:"judul"`
		Kategori   string `json:"kategori"`
		Ringkasan  string `json:"ringkasan"`
		Isi        string `json:"isi"`
		AuthorName string `json:"author_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format artikel tidak valid.")
		return
	}
	if strings.TrimSpace(req.Judul) == "" || strings.TrimSpace(req.Isi) == "" {
		writeError(w, http.StatusBadRequest, "Judul dan isi artikel wajib diisi.")
		return
	}
	if req.Kategori == "" {
		req.Kategori = "Kesehatan Umum"
	}
	if req.AuthorName == "" {
		_ = s.DB.QueryRow(`SELECT nama FROM users WHERE user_id = ?`, uid).Scan(&req.AuthorName)
	}
	if req.Ringkasan == "" {
		if len(req.Isi) > 120 {
			req.Ringkasan = req.Isi[:120] + "..."
		} else {
			req.Ringkasan = req.Isi
		}
	}

	now := models.NowRFC3339()
	res, err := s.DB.Exec(`
		INSERT INTO articles (created_by, judul, kategori, ringkasan, isi, author_name, likes_count, tanggal)
		VALUES (?, ?, ?, ?, ?, ?, 0, ?)`,
		uid, strings.TrimSpace(req.Judul), strings.TrimSpace(req.Kategori), strings.TrimSpace(req.Ringkasan), strings.TrimSpace(req.Isi), strings.TrimSpace(req.AuthorName), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menerbitkan artikel.")
		return
	}
	aid, _ := res.LastInsertId()
	s.logAudit(uid, "article", fmt.Sprintf("%d", aid), "create_article", "", req.Judul)
	writeJSON(w, http.StatusCreated, models.Article{
		ArtikelID:  aid,
		CreatedBy:  uid,
		Judul:      req.Judul,
		Kategori:   req.Kategori,
		Ringkasan:  req.Ringkasan,
		Isi:        req.Isi,
		AuthorName: req.AuthorName,
		Tanggal:    now,
	})
}

// AdminReplyTicket responds to and updates status of support tickets/complaints (FR-45, FR-73).
func (s *Server) AdminReplyTicket(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	tid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Status     string `json:"status"` // open | in_review | resolved
		AdminReply string `json:"admin_reply"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format balasan tidak valid.")
		return
	}
	if req.Status == "" {
		req.Status = "resolved"
	}

	var ticketUserID int64
	var subject string
	if s.DB.QueryRow(`SELECT user_id, subject FROM support_tickets WHERE ticket_id = ?`, tid).Scan(&ticketUserID, &subject) != nil {
		writeError(w, http.StatusNotFound, "Tiket tidak ditemukan.")
		return
	}

	now := models.NowRFC3339()
	_, err := s.DB.Exec(`UPDATE support_tickets SET status = ?, admin_reply = ?, updated_at = ? WHERE ticket_id = ?`,
		req.Status, strings.TrimSpace(req.AdminReply), now, tid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui tiket.")
		return
	}

	s.notifyUser(ticketUserID, "Tanggapan Layanan Bantuan", fmt.Sprintf("Tiket \"%s\" telah ditanggapi oleh Admin.", subject), "support", tid)
	s.logAudit(actorID, "support_ticket", fmt.Sprintf("%d", tid), "reply_ticket", "", req.Status)
	writeJSON(w, http.StatusOK, map[string]string{"message": "Balasan tiket tersimpan."})
}

// AdminListEmergencies lists emergency alerts for dispatcher monitoring (Section 1.2).
func (s *Server) AdminListEmergencies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`
		SELECT e.alert_id, e.pemesanan_id, b.booking_code, e.perawat_id, u.nama, e.severity, e.description, e.location_text, e.nearest_hospital, e.status, e.created_at, e.resolved_at
		FROM emergency_alerts e
		JOIN bookings b ON b.pemesanan_id = e.pemesanan_id
		JOIN nurses n ON n.perawat_id = e.perawat_id
		JOIN users u ON u.user_id = n.user_id
		ORDER BY e.alert_id DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat peringatan darurat.")
		return
	}
	defer rows.Close()

	list := []models.EmergencyAlert{}
	for rows.Next() {
		var a models.EmergencyAlert
		if rows.Scan(&a.AlertID, &a.PemesananID, &a.BookingCode, &a.PerawatID, &a.NurseName, &a.Severity, &a.Description, &a.LocationText, &a.NearestHospital, &a.Status, &a.CreatedAt, &a.ResolvedAt) == nil {
			list = append(list, a)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// AdminResolveEmergency acknowledges or resolves an emergency alert.
func (s *Server) AdminResolveEmergency(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	aid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var req struct {
		Status string `json:"status"`
	}
	_ = decodeJSON(r, &req)
	if req.Status == "" {
		req.Status = "resolved"
	}
	now := models.NowRFC3339()
	_, _ = s.DB.Exec(`UPDATE emergency_alerts SET status = ?, resolved_at = ? WHERE alert_id = ?`, req.Status, now, aid)
	s.logAudit(actorID, "emergency_alert", fmt.Sprintf("%d", aid), "update_status", "", req.Status)
	writeJSON(w, http.StatusOK, map[string]string{"message": "Status darurat diperbarui."})
}

// AdminUpdateCompanyProfile updates company profile and operational policies (FR-45, FR-65).
func (s *Server) AdminUpdateCompanyProfile(w http.ResponseWriter, r *http.Request) {
	actorID := middleware.UserID(r)
	var req models.CompanyProfile
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format profil perusahaan tidak valid.")
		return
	}
	_, err := s.DB.Exec(`
		UPDATE company_profile
		SET name = ?, tagline = ?, address = ?, phone = ?, email = ?, emergency_hotline = ?,
		    cancellation_fee_before_dispatch_pct = ?, cancellation_fee_on_the_way_pct = ?,
		    nurse_share_pct = ?, max_radius_km = ?, inactivity_days = ?
		WHERE id = 1`,
		req.Name, req.Tagline, req.Address, req.Phone, req.Email, req.EmergencyHotline,
		req.CancellationFeeBeforeDispatch, req.CancellationFeeOnTheWay,
		req.NurseSharePct, req.MaxRadiusKM, req.InactivityDays)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui profil perusahaan.")
		return
	}
	s.logAudit(actorID, "company_profile", "1", "update_company_profile", "", req.Name)
	writeJSON(w, http.StatusOK, s.getCompanyPolicy())
}

// AdminAuditLogs returns audit logs and auth activity logs (FR-12, FR-24, FR-46).
func (s *Server) AdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	aRows, err := s.DB.Query(`
		SELECT l.id, l.actor_user_id, COALESCE(u.nama, 'System'), l.entity_type, l.entity_id, l.action, l.old_value, l.new_value, l.created_at
		FROM audit_logs l LEFT JOIN users u ON u.user_id = l.actor_user_id
		ORDER BY l.id DESC LIMIT 50`)
	auditLogs := []models.AuditLog{}
	if err == nil {
		defer aRows.Close()
		for aRows.Next() {
			var al models.AuditLog
			if aRows.Scan(&al.ID, &al.ActorUserID, &al.ActorName, &al.EntityType, &al.EntityID, &al.Action, &al.OldValue, &al.NewValue, &al.CreatedAt) == nil {
				auditLogs = append(auditLogs, al)
			}
		}
	}

	authRows, err := s.DB.Query(`SELECT id, user_id, email, event, success, detail, created_at FROM auth_logs ORDER BY id DESC LIMIT 50`)
	authLogs := []models.AuthLog{}
	if err == nil {
		defer authRows.Close()
		for authRows.Next() {
			var lg models.AuthLog
			var sInt int
			if authRows.Scan(&lg.ID, &lg.UserID, &lg.Email, &lg.Event, &sInt, &lg.Detail, &lg.CreatedAt) == nil {
				lg.Success = sInt == 1
				authLogs = append(authLogs, lg)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"audit_logs": auditLogs,
		"auth_logs":  authLogs,
	})
}
