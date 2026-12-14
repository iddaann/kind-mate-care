package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
	"kindmatecare/backend/internal/realtime"
)

// UploadNurseCredentials updates nurse legal documents (STR, SIPP, Ijazah, Sertifikat) for admin verification (FR-14).
func (s *Server) UploadNurseCredentials(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		STRNumber       string  `json:"str_number"`
		STRExpiry       string  `json:"str_expiry"`
		SIPPNumber      string  `json:"sipp_number"`
		Specialization  string  `json:"specialization"`
		Bio             string  `json:"bio"`
		ExperienceYears int     `json:"experience_years"`
		STRDoc          string  `json:"str_doc"`
		IjazahDoc       string  `json:"ijazah_doc"`
		SertifikatDoc   string  `json:"sertifikat_doc"`
		BaseAddress     string  `json:"base_address"`
		BaseLat         float64 `json:"base_lat"`
		BaseLng         float64 `json:"base_lng"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data kredensial tidak valid.")
		return
	}
	if strings.TrimSpace(req.STRNumber) == "" || strings.TrimSpace(req.STRExpiry) == "" {
		writeError(w, http.StatusBadRequest, "Nomor STR dan masa berlaku STR wajib diisi (UU No. 36 Tahun 2014).")
		return
	}

	strURL, err := s.saveBase64Upload("str", req.STRDoc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Berkas STR tidak valid.")
		return
	}
	ijazahURL, err := s.saveBase64Upload("ijazah", req.IjazahDoc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Berkas Ijazah tidak valid.")
		return
	}
	certURL, err := s.saveBase64Upload("cert", req.SertifikatDoc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Berkas Sertifikat tidak valid.")
		return
	}

	var curSTR, curIjazah, curCert string
	_ = s.DB.QueryRow(`SELECT str_doc_url, ijazah_doc_url, sertifikat_doc_url FROM nurses WHERE user_id = ?`, uid).
		Scan(&curSTR, &curIjazah, &curCert)
	if strURL == "" {
		strURL = curSTR
	}
	if ijazahURL == "" {
		ijazahURL = curIjazah
	}
	if certURL == "" {
		certURL = curCert
	}
	if req.ExperienceYears <= 0 {
		req.ExperienceYears = 1
	}
	if req.BaseLat == 0 && req.BaseLng == 0 {
		req.BaseLat = -6.2615
		req.BaseLng = 106.8106
	}

	_, err = s.DB.Exec(`
		UPDATE nurses
		SET str_number = ?, str_expiry = ?, sipp_number = ?, specialization = ?, bio = ?, experience_years = ?,
		    str_doc_url = ?, ijazah_doc_url = ?, sertifikat_doc_url = ?,
		    base_address = COALESCE(NULLIF(?, ''), base_address), base_lat = ?, base_lng = ?,
		    status_verifikasi = 'pending', verification_note = 'Menunggu verifikasi ulang oleh Admin HR.'
		WHERE user_id = ?`,
		strings.TrimSpace(req.STRNumber), strings.TrimSpace(req.STRExpiry), strings.TrimSpace(req.SIPPNumber),
		strings.TrimSpace(req.Specialization), strings.TrimSpace(req.Bio), req.ExperienceYears,
		strURL, ijazahURL, certURL, strings.TrimSpace(req.BaseAddress), req.BaseLat, req.BaseLng, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan kredensial perawat.")
		return
	}

	s.notifyAdmins("Verifikasi Mitra Baru", fmt.Sprintf("Perawat mengajukan verifikasi kredibilitas STR %s.", req.STRNumber), "verification", uid)
	s.logAudit(uid, "nurse", fmt.Sprintf("%d", uid), "upload_credentials", "", req.STRNumber)
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, user)
}

// UpdateNurseAvailability toggles nurse availability schedule (Section 6).
func (s *Server) UpdateNurseAvailability(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		IsAvailable bool `json:"is_available"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	avail := 0
	if req.IsAvailable {
		avail = 1
	}
	_, err := s.DB.Exec(`UPDATE nurses SET is_available = ? WHERE user_id = ?`, avail, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui ketersediaan.")
		return
	}
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, user)
}

// NurseRespondBooking allows assigned nurse to accept or reject a booking (FR-59).
func (s *Server) NurseRespondBooking(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Action string `json:"action"` // accept | reject
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}

	var statusVerif string
	if s.DB.QueryRow(`SELECT status_verifikasi FROM nurses WHERE user_id = ?`, uid).Scan(&statusVerif) != nil || statusVerif != "verified" {
		writeError(w, http.StatusForbidden, "Akun perawat Anda harus terverifikasi Admin sebelum menerima pesanan.")
		return
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePerawat)
	if err != nil || b.PerawatUserID == nil || *b.PerawatUserID != uid {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan untuk Anda.")
		return
	}
	if b.Status != models.BookingPendingNurse {
		writeError(w, http.StatusBadRequest, "Pesanan sudah diproses sebelumnya.")
		return
	}

	now := models.NowRFC3339()
	var newStatus, notifTitle, notifBody string
	switch req.Action {
	case "accept":
		newStatus = models.BookingAccepted
		notifTitle = "Pesanan Diterima Perawat"
		notifBody = fmt.Sprintf("%s menerima pesanan %s. Silakan lanjutkan pembayaran.", b.PerawatName, b.BookingCode)
	case "reject":
		newStatus = models.BookingRejected
		notifTitle = "Perawat Tidak Tersedia"
		notifBody = fmt.Sprintf("Pesanan %s ditolak perawat. Silakan pilih perawat lain yang tersedia.", b.BookingCode)
	default:
		writeError(w, http.StatusBadRequest, "Aksi harus accept atau reject.")
		return
	}

	_, err = s.DB.Exec(`UPDATE bookings SET status = ?, updated_at = ? WHERE pemesanan_id = ?`, newStatus, now, bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui status pesanan.")
		return
	}

	s.notifyUser(b.PasienUserID, notifTitle, notifBody, "booking", bookingID)
	s.Hub.SendToUsers([]int64{b.PasienUserID, uid}, realtime.Event{
		Type:      "booking_status",
		BookingID: bookingID,
		Payload:   map[string]any{"status": newStatus},
	})
	s.logAudit(uid, "booking", fmt.Sprintf("%d", bookingID), "nurse_"+req.Action, b.Status, newStatus)

	updated, _ := s.loadBooking(bookingID, uid, models.RolePerawat)
	writeJSON(w, http.StatusOK, updated)
}

// NurseUpdateServiceStatus advances booking through on_the_way (with ETA), in_progress, and completed (FR-58, FR-76, FR-77, 2.4.3).
func (s *Server) NurseUpdateServiceStatus(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Status     string `json:"status"` // on_the_way | in_progress | completed
		ETAMinutes int    `json:"eta_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePerawat)
	if err != nil || b.PerawatUserID == nil || *b.PerawatUserID != uid {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}

	valid := (b.Status == models.BookingPaid && req.Status == models.BookingOnTheWay) ||
		((b.Status == models.BookingPaid || b.Status == models.BookingOnTheWay) && req.Status == models.BookingInProgress) ||
		(b.Status == models.BookingInProgress && req.Status == models.BookingCompleted)
	if !valid {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Transisi status dari %s ke %s tidak valid.", b.Status, req.Status))
		return
	}

	now := models.NowRFC3339()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses pembaruan status.")
		return
	}
	defer tx.Rollback()

	revoked := 0
	if req.Status == models.BookingCompleted {
		revoked = 1 // 2.4.3: Revoke medical record access when service ends
	}
	_, err = tx.Exec(`UPDATE bookings SET status = ?, eta_minutes = ?, medical_access_revoked = ?, updated_at = ? WHERE pemesanan_id = ?`,
		req.Status, req.ETAMinutes, revoked, now, bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui status layanan.")
		return
	}

	// FR-58: Credit nurse wallet securely on completion
	if req.Status == models.BookingCompleted && b.PerawatID != nil {
		_, err = tx.Exec(`UPDATE nurses SET saldo = saldo + ? WHERE perawat_id = ?`, b.NurseShareAmount, *b.PerawatID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal memperbarui saldo perawat.")
			return
		}
		_, err = tx.Exec(`UPDATE wallets SET balance = balance + ?, updated_at = ? WHERE user_id = ?`, b.NurseShareAmount, now, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal memperbarui dompet perawat.")
			return
		}
		var wid int64
		if tx.QueryRow(`SELECT wallet_id FROM wallets WHERE user_id = ?`, uid).Scan(&wid) == nil {
			_, _ = tx.Exec(`INSERT INTO wallet_transactions (wallet_id, booking_id, type, amount, description, created_at) VALUES (?, ?, 'earning', ?, ?, ?)`,
				wid, bookingID, b.NurseShareAmount, fmt.Sprintf("Jasa pendampingan %s", b.BookingCode), now)
		}
		_, _ = tx.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'nurse_payout', ?, ?, ?)`,
			bookingID, -b.NurseShareAmount, fmt.Sprintf("Alokasi saldo perawat %s", b.BookingCode), now)
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan perubahan status.")
		return
	}

	var msg string
	switch req.Status {
	case models.BookingOnTheWay:
		msg = fmt.Sprintf("%s sedang menuju lokasi (estimasi tiba %d menit).", b.PerawatName, req.ETAMinutes)
	case models.BookingInProgress:
		msg = fmt.Sprintf("Layanan %s telah dimulai oleh %s.", b.BookingCode, b.PerawatName)
	case models.BookingCompleted:
		msg = fmt.Sprintf("Layanan %s telah selesai. Silakan berikan penilaian Anda.", b.BookingCode)
	}
	s.notifyUser(b.PasienUserID, "Pembaruan Status Layanan", msg, "booking", bookingID)
	s.Hub.SendToUsers([]int64{b.PasienUserID, uid}, realtime.Event{
		Type:      "booking_status",
		BookingID: bookingID,
		Payload: map[string]any{
			"status":      req.Status,
			"eta_minutes": req.ETAMinutes,
		},
	})

	updated, _ := s.loadBooking(bookingID, uid, models.RolePerawat)
	writeJSON(w, http.StatusOK, updated)
}

// CreateCareLog records patient care progress / vitals (Section 1.2 Logbook Digital, FR-78, FR-79, 2.4.2 offline sync idempotency).
func (s *Server) CreateCareLog(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		BloodPressure    string `json:"blood_pressure"`
		HeartRate        int    `json:"heart_rate"`
		Temperature      string `json:"temperature"`
		OxygenSaturation int    `json:"oxygen_saturation"`
		NutritionIntake  string `json:"nutrition_intake"`
		ActivitySummary  string `json:"activity_summary"`
		ClinicalNotes    string `json:"clinical_notes"`
		ClientLocalID    string `json:"client_local_id"`
		RecordedAt       string `json:"recorded_at"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format catatan layanan tidak valid.")
		return
	}
	if strings.TrimSpace(req.BloodPressure) == "" || req.HeartRate <= 0 {
		writeError(w, http.StatusBadRequest, "Tekanan darah dan detak jantung wajib diisi.")
		return
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePerawat)
	if err != nil || b.PerawatUserID == nil || *b.PerawatUserID != uid || b.PerawatID == nil {
		writeError(w, http.StatusForbidden, "Hanya perawat yang bertugas pada pesanan ini yang dapat mengisi logbook.")
		return
	}
	if b.Status != models.BookingInProgress && b.Status != models.BookingPaid && b.Status != models.BookingOnTheWay {
		writeError(w, http.StatusBadRequest, "Logbook hanya dapat diisi selama layanan aktif berlangsung.")
		return
	}

	now := models.NowRFC3339()
	recordedAt := req.RecordedAt
	if recordedAt == "" {
		recordedAt = now
	}

	// Idempotent insert for offline-first sync queue (Section 2.4.2)
	if req.ClientLocalID != "" {
		var existingID int64
		if s.DB.QueryRow(`SELECT log_id FROM care_logs WHERE pemesanan_id = ? AND client_local_id = ?`, bookingID, req.ClientLocalID).Scan(&existingID) == nil {
			logs, _ := s.fetchCareLogs(bookingID)
			writeJSON(w, http.StatusOK, logs)
			return
		}
	}

	res, err := s.DB.Exec(`
		INSERT INTO care_logs (pemesanan_id, perawat_id, blood_pressure, heart_rate, temperature, oxygen_saturation, nutrition_intake, activity_summary, clinical_notes, client_local_id, recorded_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		bookingID, *b.PerawatID, strings.TrimSpace(req.BloodPressure), req.HeartRate, strings.TrimSpace(req.Temperature),
		req.OxygenSaturation, strings.TrimSpace(req.NutritionIntake), strings.TrimSpace(req.ActivitySummary),
		strings.TrimSpace(req.ClinicalNotes), strings.TrimSpace(req.ClientLocalID), recordedAt, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan catatan logbook.")
		return
	}
	logID, _ := res.LastInsertId()

	entry := models.CareLog{
		LogID:            logID,
		PemesananID:      bookingID,
		PerawatID:        *b.PerawatID,
		NurseName:        b.PerawatName,
		BloodPressure:    req.BloodPressure,
		HeartRate:        req.HeartRate,
		Temperature:      req.Temperature,
		OxygenSaturation: req.OxygenSaturation,
		NutritionIntake:  req.NutritionIntake,
		ActivitySummary:  req.ActivitySummary,
		ClinicalNotes:    req.ClinicalNotes,
		ClientLocalID:    req.ClientLocalID,
		RecordedAt:       recordedAt,
		CreatedAt:        now,
	}

	s.notifyUser(b.PasienUserID, "Pembaruan Logbook Kesehatan", fmt.Sprintf("%s menambahkan catatan tanda vital terbaru (TD: %s, Nadi: %d).", b.PerawatName, req.BloodPressure, req.HeartRate), "booking", bookingID)
	s.Hub.SendToUsers([]int64{b.PasienUserID}, realtime.Event{
		Type:      "care_log",
		BookingID: bookingID,
		Payload:   entry,
	})

	writeJSON(w, http.StatusCreated, entry)
}

// ListCareLogs returns chronological care logbook entries for a booking (FR-79).
func (s *Server) ListCareLogs(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	b, err := s.loadBooking(bookingID, uid, role)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}
	if role == models.RolePasien && b.PasienUserID != uid {
		writeError(w, http.StatusForbidden, "Akses ditolak.")
		return
	}
	if role == models.RolePerawat && (b.PerawatUserID == nil || *b.PerawatUserID != uid) {
		writeError(w, http.StatusForbidden, "Akses ditolak.")
		return
	}

	logs, err := s.fetchCareLogs(bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat catatan layanan.")
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) fetchCareLogs(bookingID int64) ([]models.CareLog, error) {
	rows, err := s.DB.Query(`
		SELECT c.log_id, c.pemesanan_id, c.perawat_id, u.nama, c.blood_pressure, c.heart_rate,
		       c.temperature, c.oxygen_saturation, c.nutrition_intake, c.activity_summary, c.clinical_notes,
		       c.client_local_id, c.recorded_at, c.created_at
		FROM care_logs c
		JOIN nurses n ON n.perawat_id = c.perawat_id
		JOIN users u ON u.user_id = n.user_id
		WHERE c.pemesanan_id = ?
		ORDER BY c.recorded_at DESC`, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := []models.CareLog{}
	for rows.Next() {
		var l models.CareLog
		if rows.Scan(&l.LogID, &l.PemesananID, &l.PerawatID, &l.NurseName, &l.BloodPressure, &l.HeartRate,
			&l.Temperature, &l.OxygenSaturation, &l.NutritionIntake, &l.ActivitySummary, &l.ClinicalNotes,
			&l.ClientLocalID, &l.RecordedAt, &l.CreatedAt) == nil {
			list = append(list, l)
		}
	}
	return list, nil
}

// TriggerEmergency creates an Emergency Alert linking nurse, admin center, and referral hospital (Section 1.2 & Permenkes 47/2018).
func (s *Server) TriggerEmergency(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Severity        string `json:"severity"`
		Description     string `json:"description"`
		NearestHospital string `json:"nearest_hospital"`
	}
	_ = decodeJSON(r, &req)
	if req.Severity == "" {
		req.Severity = "critical"
	}
	if strings.TrimSpace(req.Description) == "" {
		req.Description = "Darurat medis di lokasi layanan, membutuhkan respons cepat & rujukan."
	}
	if strings.TrimSpace(req.NearestHospital) == "" {
		req.NearestHospital = "RSUP Fatmawati / RS Pondok Indah (Hotline 119)"
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePerawat)
	if err != nil || b.PerawatUserID == nil || *b.PerawatUserID != uid || b.PerawatID == nil {
		writeError(w, http.StatusForbidden, "Hanya perawat bertugas yang dapat memicu tombol darurat.")
		return
	}

	now := models.NowRFC3339()
	res, err := s.DB.Exec(`
		INSERT INTO emergency_alerts (pemesanan_id, perawat_id, severity, description, location_text, nearest_hospital, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'open', ?)`,
		bookingID, *b.PerawatID, req.Severity, req.Description, b.Lokasi, req.NearestHospital, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mencatat sinyal darurat.")
		return
	}
	alertID, _ := res.LastInsertId()

	alert := models.EmergencyAlert{
		AlertID:         alertID,
		PemesananID:     bookingID,
		BookingCode:     b.BookingCode,
		PerawatID:       *b.PerawatID,
		NurseName:       b.PerawatName,
		Severity:        req.Severity,
		Description:     req.Description,
		LocationText:    b.Lokasi,
		NearestHospital: req.NearestHospital,
		Status:          "open",
		CreatedAt:       now,
	}

	s.notifyAdmins("DARURAT MEDIS: "+b.BookingCode, fmt.Sprintf("%s melaporkan kondisi darurat di %s. Rujukan: %s", b.PerawatName, b.Lokasi, req.NearestHospital), "emergency", bookingID)
	s.notifyUser(b.PasienUserID, "Peringatan Darurat Medis", fmt.Sprintf("Perawat mengaktifkan protokol darurat untuk %s. Tim KMC & rujukan %s telah dihubungi.", b.BookingCode, req.NearestHospital), "emergency", bookingID)
	s.Hub.BroadcastAll(realtime.Event{
		Type:      "emergency_alert",
		BookingID: bookingID,
		Payload:   alert,
	})

	writeJSON(w, http.StatusCreated, alert)
}

// GetWallet returns nurse wallet balance, transaction history, and withdrawal records (FR-40, FR-41, FR-42).
func (s *Server) GetWallet(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var wallet models.Wallet
	err := s.DB.QueryRow(`SELECT wallet_id, user_id, balance, updated_at FROM wallets WHERE user_id = ?`, uid).
		Scan(&wallet.WalletID, &wallet.UserID, &wallet.Balance, &wallet.UpdatedAt)
	if err == sql.ErrNoRows {
		now := models.NowRFC3339()
		res, _ := s.DB.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 0, ?)`, uid, now)
		wid, _ := res.LastInsertId()
		wallet = models.Wallet{WalletID: wid, UserID: uid, Balance: 0, UpdatedAt: now}
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat dompet perawat.")
		return
	}

	txRows, err := s.DB.Query(`
		SELECT tx_id, wallet_id, booking_id, type, amount, description, created_at
		FROM wallet_transactions WHERE wallet_id = ? ORDER BY tx_id DESC`, wallet.WalletID)
	if err == nil {
		defer txRows.Close()
		for txRows.Next() {
			var wt models.WalletTransaction
			var bid sql.NullInt64
			if txRows.Scan(&wt.TxID, &wt.WalletID, &bid, &wt.Type, &wt.Amount, &wt.Description, &wt.CreatedAt) == nil {
				if bid.Valid {
					v := bid.Int64
					wt.BookingID = &v
				}
				wallet.Transactions = append(wallet.Transactions, wt)
			}
		}
	}

	wRows, err := s.DB.Query(`
		SELECT withdrawal_id, user_id, amount, method, account_number, account_name, status, created_at
		FROM withdrawals WHERE user_id = ? ORDER BY withdrawal_id DESC`, uid)
	withdrawals := []models.Withdrawal{}
	if err == nil {
		defer wRows.Close()
		for wRows.Next() {
			var wd models.Withdrawal
			if wRows.Scan(&wd.WithdrawalID, &wd.UserID, &wd.Amount, &wd.Method, &wd.AccountNumber, &wd.AccountName, &wd.Status, &wd.CreatedAt) == nil {
				withdrawals = append(withdrawals, wd)
			}
		}
	}

	methods := []map[string]string{
		{"code": "bank_bca", "label": "Transfer Bank BCA"},
		{"code": "bank_mandiri", "label": "Transfer Bank Mandiri"},
		{"code": "bank_bri", "label": "Transfer Bank BRI"},
		{"code": "ewallet_gopay", "label": "GoPay"},
		{"code": "ewallet_ovo", "label": "OVO"},
		{"code": "ewallet_dana", "label": "DANA"},
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"wallet":             wallet,
		"withdrawals":        withdrawals,
		"withdrawal_methods": methods,
	})
}

// WithdrawSaldo processes nurse balance withdrawal <= current balance (FR-41, FR-61, NFR 4.1).
func (s *Server) WithdrawSaldo(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		Amount        float64 `json:"amount"`
		Method        string  `json:"method"`
		AccountNumber string  `json:"account_number"`
		AccountName   string  `json:"account_name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format penarikan saldo tidak valid.")
		return
	}
	if req.Amount < 20000 {
		writeError(w, http.StatusBadRequest, "Minimal penarikan saldo adalah Rp 20.000.")
		return
	}
	if strings.TrimSpace(req.Method) == "" || strings.TrimSpace(req.AccountNumber) == "" || strings.TrimSpace(req.AccountName) == "" {
		writeError(w, http.StatusBadRequest, "Metode, nomor rekening/e-wallet, dan nama pemilik wajib diisi.")
		return
	}

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses penarikan.")
		return
	}
	defer tx.Rollback()

	var wid int64
	var balance float64
	if err := tx.QueryRow(`SELECT wallet_id, balance FROM wallets WHERE user_id = ?`, uid).Scan(&wid, &balance); err != nil {
		writeError(w, http.StatusNotFound, "Dompet tidak ditemukan.")
		return
	}
	if req.Amount > balance {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Saldo tidak mencukupi. Saldo tersedia: Rp %.0f.", balance))
		return
	}

	now := models.NowRFC3339()
	if _, err := tx.Exec(`UPDATE wallets SET balance = balance - ?, updated_at = ? WHERE wallet_id = ?`, req.Amount, now, wid); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengurangi saldo dompet.")
		return
	}
	if _, err := tx.Exec(`UPDATE nurses SET saldo = saldo - ? WHERE user_id = ?`, req.Amount, uid); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyinkronkan saldo perawat.")
		return
	}
	res, err := tx.Exec(`
		INSERT INTO withdrawals (user_id, amount, method, account_number, account_name, status, created_at)
		VALUES (?, ?, ?, ?, ?, 'completed', ?)`,
		uid, req.Amount, req.Method, strings.TrimSpace(req.AccountNumber), strings.TrimSpace(req.AccountName), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mencatat penarikan saldo.")
		return
	}
	wdID, _ := res.LastInsertId()

	_, _ = tx.Exec(`
		INSERT INTO wallet_transactions (wallet_id, type, amount, description, created_at)
		VALUES (?, 'withdrawal', ?, ?, ?)`,
		wid, -req.Amount, fmt.Sprintf("Penarikan via %s (%s)", req.Method, req.AccountNumber), now)

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyelesaikan penarikan saldo.")
		return
	}

	s.logAudit(uid, "withdrawal", fmt.Sprintf("%d", wdID), "withdraw_saldo", fmt.Sprintf("%.0f", balance), fmt.Sprintf("%.0f", balance-req.Amount))
	writeJSON(w, http.StatusCreated, models.Withdrawal{
		WithdrawalID:  wdID,
		UserID:        uid,
		Amount:        req.Amount,
		Method:        req.Method,
		AccountNumber: req.AccountNumber,
		AccountName:   req.AccountName,
		Status:        "completed",
		CreatedAt:     now,
	})
}
