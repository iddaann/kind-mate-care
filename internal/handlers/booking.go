package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/crypto"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
	"kindmatecare/backend/internal/realtime"
)

type createBookingRequest struct {
	PackageID        int64                        `json:"package_id"`
	PerawatID        *int64                       `json:"perawat_id"`
	MedicalRecordID  *int64                       `json:"medical_record_id"`
	PatientSnapshot  *models.PatientMedicalRecord `json:"patient_snapshot"`
	DurationType     string                       `json:"duration_type"` // hourly | daily | recovery
	DurationValue    int                          `json:"duration_value"`
	ScheduledStartAt string                       `json:"scheduled_start_at"`
	Lokasi           string                       `json:"lokasi"`
	Lat              float64                      `json:"lat"`
	Lng              float64                      `json:"lng"`
	SpecialCondition bool                         `json:"special_condition"`
	Notes            string                       `json:"notes"`
}

// CreateBooking creates a new homecare booking (FR-25, FR-47, FR-48, FR-49, FR-50, 2.4.3 radius check).
func (s *Server) CreateBooking(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)
	// FR-25: Only pasien (or superadmin acting on test/support if needed, strictly guard non-patient)
	if role != models.RolePasien {
		writeError(w, http.StatusForbidden, "Hanya pengguna dengan peran Pasien yang dapat membuat pemesanan layanan.")
		return
	}

	var req createBookingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format pemesanan tidak valid.")
		return
	}
	if strings.TrimSpace(req.Lokasi) == "" {
		writeError(w, http.StatusBadRequest, "Alamat lokasi layanan wajib diisi.")
		return
	}
	if req.Lat == 0 && req.Lng == 0 {
		req.Lat = -6.2567
		req.Lng = 106.8012
	}

	startAt, err := time.Parse(time.RFC3339, req.ScheduledStartAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Format jadwal mulai tidak valid (gunakan ISO-8601/RFC3339).")
		return
	}

	quote, err := s.computeQuote(req.PackageID, req.DurationType, req.DurationValue, req.SpecialCondition)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var endAt time.Time
	switch req.DurationType {
	case "hourly":
		endAt = startAt.Add(time.Duration(quote.DurationValue) * time.Hour)
	case "daily":
		endAt = startAt.Add(time.Duration(quote.DurationValue*12) * time.Hour)
	case "recovery":
		endAt = startAt.Add(time.Duration(quote.DurationValue*7*24) * time.Hour)
	}

	// Resolve medical record snapshot (FR-49 reusable medical record)
	var snapshot models.PatientMedicalRecord
	if req.MedicalRecordID != nil && *req.MedicalRecordID > 0 {
		var enc string
		err := s.DB.QueryRow(`
			SELECT record_id, user_id, patient_name, age, gender, blood_type, relation, encrypted_medical_data, updated_at, created_at
			FROM patient_medical_records WHERE record_id = ? AND user_id = ?`, *req.MedicalRecordID, uid).
			Scan(&snapshot.RecordID, &snapshot.UserID, &snapshot.PatientName, &snapshot.Age, &snapshot.Gender, &snapshot.BloodType, &snapshot.Relation, &enc, &snapshot.UpdatedAt, &snapshot.CreatedAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Rekam medis yang dipilih tidak ditemukan.")
			return
		}
		if plain, dErr := crypto.DecryptPHI(enc, s.Cfg.PHIEncryptionKey); dErr == nil {
			_ = json.Unmarshal([]byte(plain), &snapshot.MedicalData)
		}
	} else if req.PatientSnapshot != nil && strings.TrimSpace(req.PatientSnapshot.PatientName) != "" {
		snapshot = *req.PatientSnapshot
		snapshot.UserID = uid
	} else {
		writeError(w, http.StatusBadRequest, "Pilih rekam medis tersimpan atau lengkapi data pasien.")
		return
	}

	snapJSON, _ := json.Marshal(snapshot)
	encSnap, err := crypto.EncryptPHI(string(snapJSON), s.Cfg.PHIEncryptionKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengamankan data medis pasien.")
		return
	}

	// Nurse selection + verification + 50KM radius rule (FR-16, 2.4.3)
	policy := s.getCompanyPolicy()
	var selectedNurseID int64
	var nurseUserID int64
	var nurseLat, nurseLng, nurseRadius float64
	if req.PerawatID != nil && *req.PerawatID > 0 {
		var statusVerif string
		err := s.DB.QueryRow(`
			SELECT perawat_id, user_id, status_verifikasi, base_lat, base_lng, service_radius_km
			FROM nurses WHERE perawat_id = ?`, *req.PerawatID).
			Scan(&selectedNurseID, &nurseUserID, &statusVerif, &nurseLat, &nurseLng, &nurseRadius)
		if err != nil {
			writeError(w, http.StatusNotFound, "Perawat yang dipilih tidak ditemukan.")
			return
		}
		if statusVerif != "verified" {
			writeError(w, http.StatusBadRequest, "Perawat belum terverifikasi oleh Admin (STR/SIPP).")
			return
		}
	} else {
		// Auto-select nearest verified available nurse
		rows, err := s.DB.Query(`
			SELECT n.perawat_id, n.user_id, n.base_lat, n.base_lng, n.service_radius_km
			FROM nurses n JOIN users u ON u.user_id = n.user_id
			WHERE n.status_verifikasi = 'verified' AND u.status_akun = 'active' AND n.is_available = 1
			ORDER BY n.rating_avg DESC`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal mencari perawat tersedia.")
			return
		}
		bestDist := math.MaxFloat64
		for rows.Next() {
			var nid, nuid int64
			var bLat, bLng, rKM float64
			if rows.Scan(&nid, &nuid, &bLat, &bLng, &rKM) == nil {
				d := haversineKM(req.Lat, req.Lng, bLat, bLng)
				if d < bestDist {
					bestDist = d
					selectedNurseID = nid
					nurseUserID = nuid
					nurseLat, nurseLng, nurseRadius = bLat, bLng, rKM
				}
			}
		}
		rows.Close()
		if selectedNurseID == 0 {
			writeError(w, http.StatusBadRequest, "Belum ada perawat terverifikasi yang tersedia saat ini.")
			return
		}
	}

	distKM := haversineKM(req.Lat, req.Lng, nurseLat, nurseLng)
	maxAllowed := policy.MaxRadiusKM
	if nurseRadius > 0 && nurseRadius < maxAllowed {
		maxAllowed = nurseRadius
	}
	if distKM > maxAllowed {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Lokasi layanan berjarak %.1f KM dari mitra, melebihi batas radius layanan %.0f KM.", distKM, maxAllowed))
		return
	}

	pasienID, err := s.ensurePatientID(uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyiapkan profil pasien.")
		return
	}

	now := models.NowRFC3339()
	code := fmt.Sprintf("KMC-%d", time.Now().Unix()%1000000)
	specialInt := 0
	if req.SpecialCondition {
		specialInt = 1
	}

	res, err := s.DB.Exec(`
		INSERT INTO bookings (
			booking_code, pasien_id, perawat_id, package_id, medical_record_id, patient_snapshot_enc,
			duration_type, duration_value, scheduled_start_at, scheduled_end_at,
			lokasi, lat, lng, distance_km, base_price, medical_surcharge, platform_fee, total_biaya, nurse_share_amount,
			status, special_condition, notes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending_nurse', ?, ?, ?, ?)`,
		code, pasienID, selectedNurseID, req.PackageID, req.MedicalRecordID, encSnap,
		quote.DurationType, quote.DurationValue, startAt.UTC().Format(time.RFC3339), endAt.UTC().Format(time.RFC3339),
		strings.TrimSpace(req.Lokasi), req.Lat, req.Lng, distKM, quote.BasePrice, quote.MedicalSurcharge, quote.PlatformFee, quote.TotalBiaya, quote.NurseShareAmount,
		specialInt, strings.TrimSpace(req.Notes), now, now,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal membuat pemesanan.")
		return
	}
	bookingID, _ := res.LastInsertId()

	// FR-71 & FR-80: Notify selected nurse + schedule reminder notification
	s.notifyUser(nurseUserID, "Permintaan Layanan Baru", fmt.Sprintf("Pesanan %s (%s) menunggu konfirmasi Anda.", code, quote.PackageName), "booking", bookingID)
	s.notifyUser(uid, "Pemesanan Diajukan", fmt.Sprintf("Pesanan %s berhasil diajukan dan menunggu konfirmasi perawat.", code), "booking", bookingID)
	s.logAudit(uid, "booking", fmt.Sprintf("%d", bookingID), "create_booking", "", code)

	booking, _ := s.loadBooking(bookingID, uid, role)
	writeJSON(w, http.StatusCreated, booking)
}

// ReassignNurse allows a patient to pick another nurse if the previous nurse rejected (Activity Diagram: Cari Perawat Lain).
func (s *Server) ReassignNurse(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		PerawatID int64 `json:"perawat_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.PerawatID <= 0 {
		writeError(w, http.StatusBadRequest, "Pilih perawat pengganti yang valid.")
		return
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePasien)
	if err != nil || b.PasienUserID != uid {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}
	if b.Status != models.BookingRejected && b.Status != models.BookingPendingNurse {
		writeError(w, http.StatusBadRequest, "Perawat hanya dapat diganti saat status menunggu atau ditolak.")
		return
	}

	var nurseUID int64
	var statusVerif string
	var bLat, bLng float64
	if s.DB.QueryRow(`SELECT user_id, status_verifikasi, base_lat, base_lng FROM nurses WHERE perawat_id = ?`, req.PerawatID).
		Scan(&nurseUID, &statusVerif, &bLat, &bLng) != nil || statusVerif != "verified" {
		writeError(w, http.StatusBadRequest, "Perawat pengganti tidak ditemukan atau belum terverifikasi.")
		return
	}
	dist := haversineKM(b.Lat, b.Lng, bLat, bLng)
	if dist > s.getCompanyPolicy().MaxRadiusKM {
		writeError(w, http.StatusBadRequest, "Perawat di luar radius layanan maksimal 50 KM.")
		return
	}

	now := models.NowRFC3339()
	_, _ = s.DB.Exec(`UPDATE bookings SET perawat_id = ?, distance_km = ?, status = 'pending_nurse', updated_at = ? WHERE pemesanan_id = ?`,
		req.PerawatID, dist, now, bookingID)
	s.notifyUser(nurseUID, "Permintaan Layanan Baru", fmt.Sprintf("Pesanan %s dialihkan kepada Anda.", b.BookingCode), "booking", bookingID)

	updated, _ := s.loadBooking(bookingID, uid, models.RolePasien)
	writeJSON(w, http.StatusOK, updated)
}

// ListMyBookings lists bookings tailored by the caller's role (FR-35, FR-39, FR-43, FR-45).
func (s *Server) ListMyBookings(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)

	var query string
	var args []any
	baseSelect := `SELECT b.pemesanan_id FROM bookings b `
	switch role {
	case models.RolePasien:
		query = baseSelect + `JOIN patients p ON p.pasien_id = b.pasien_id WHERE p.user_id = ? ORDER BY b.created_at DESC`
		args = append(args, uid)
	case models.RolePerawat:
		query = baseSelect + `JOIN nurses n ON n.perawat_id = b.perawat_id WHERE n.user_id = ? ORDER BY b.created_at DESC`
		args = append(args, uid)
	default:
		query = baseSelect + `ORDER BY b.created_at DESC`
	}

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat riwayat pemesanan.")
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

	list := make([]*models.Booking, 0, len(ids))
	for _, id := range ids {
		if b, err := s.loadBooking(id, uid, role); err == nil {
			list = append(list, b)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// GetBooking returns full details of a booking enforcing PHI access boundaries (2.4.3, FR-60).
func (s *Server) GetBooking(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, b)
}

// PayBooking processes payment after nurse acceptance and validates exact amount (FR-51, FR-53, FR-54, FR-68, FR-69).
func (s *Server) PayBooking(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Metode     string  `json:"metode"`
		PaidAmount float64 `json:"paid_amount"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format pembayaran tidak valid.")
		return
	}
	if strings.TrimSpace(req.Metode) == "" {
		req.Metode = "qris"
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePasien)
	if err != nil || b.PasienUserID != uid {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}
	if b.Status != models.BookingAccepted {
		writeError(w, http.StatusBadRequest, "Pembayaran hanya dapat dilakukan setelah perawat menerima pesanan.")
		return
	}

	now := models.NowRFC3339()
	payCode := fmt.Sprintf("PAY-%s-%d", strings.ToUpper(strings.ReplaceAll(req.Metode, "_", "")), time.Now().Unix()%100000)

	// FR-53: Reject payment if amount does not match expected total_biaya
	if math.Abs(req.PaidAmount-b.TotalBiaya) > 0.01 {
		_, _ = s.DB.Exec(`
			INSERT INTO payments (pemesanan_id, metode, expected_amount, paid_amount, status, payment_code, created_at)
			VALUES (?, ?, ?, ?, 'rejected_amount_mismatch', ?, ?)`,
			bookingID, req.Metode, b.TotalBiaya, req.PaidAmount, payCode, now)
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Nominal pembayaran ditolak. Jumlah wajib dibayar adalah Rp %.0f (Anda mengirim Rp %.0f).", b.TotalBiaya, req.PaidAmount))
		return
	}

	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses transaksi pembayaran.")
		return
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO payments (pemesanan_id, metode, expected_amount, paid_amount, status, payment_code, paid_at, created_at)
		VALUES (?, ?, ?, ?, 'paid', ?, ?, ?)`,
		bookingID, req.Metode, b.TotalBiaya, req.PaidAmount, payCode, now, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mencatat pembayaran.")
		return
	}

	// FR-54: Ensure funds enter company ledger
	_, err = tx.Exec(`
		INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at)
		VALUES (?, 'income', ?, ?, ?)`,
		bookingID, b.TotalBiaya, fmt.Sprintf("Pembayaran layanan %s (%s)", b.BookingCode, req.Metode), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mencatat kas perusahaan.")
		return
	}

	_, err = tx.Exec(`UPDATE bookings SET status = 'paid', updated_at = ? WHERE pemesanan_id = ?`, now, bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui status pesanan.")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyelesaikan pembayaran.")
		return
	}

	s.notifyUser(uid, "Pembayaran Berhasil", fmt.Sprintf("Pembayaran %s sebesar Rp %.0f terverifikasi.", b.BookingCode, b.TotalBiaya), "payment", bookingID)
	if b.PerawatUserID != nil {
		s.notifyUser(*b.PerawatUserID, "Pesanan Sudah Dibayar", fmt.Sprintf("Pasien telah menyelesaikan pembayaran %s. Anda siap menuju lokasi sesuai jadwal.", b.BookingCode), "payment", bookingID)
		s.Hub.SendToUsers([]int64{uid, *b.PerawatUserID}, realtime.Event{
			Type:      "booking_status",
			BookingID: bookingID,
			Payload:   map[string]any{"status": models.BookingPaid},
		})
	}
	s.logAudit(uid, "payment", fmt.Sprintf("%d", bookingID), "pay_booking", "", fmt.Sprintf("%.0f", req.PaidAmount))

	updated, _ := s.loadBooking(bookingID, uid, models.RolePasien)
	writeJSON(w, http.StatusOK, updated)
}

// CancelBooking cancels a booking before or after payment with refund policy enforcement (FR-52, 2.4.3).
func (s *Server) CancelBooking(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &req)

	b, err := s.loadBooking(bookingID, uid, role)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}
	if role == models.RolePasien && b.PasienUserID != uid {
		writeError(w, http.StatusForbidden, "Akses ditolak.")
		return
	}
	if b.Status == models.BookingInProgress || b.Status == models.BookingCompleted || b.Status == models.BookingCancelled {
		writeError(w, http.StatusBadRequest, "Pesanan pada status ini tidak dapat dibatalkan.")
		return
	}

	policy := s.getCompanyPolicy()
	var refundAmt, nurseComp float64
	if b.Status == models.BookingPaid {
		penaltyPct := policy.CancellationFeeBeforeDispatch
		refundAmt = math.Round(b.TotalBiaya * (100 - penaltyPct) / 100.0)
	} else if b.Status == models.BookingOnTheWay {
		penaltyPct := policy.CancellationFeeOnTheWay
		refundAmt = math.Round(b.TotalBiaya * (100 - penaltyPct) / 100.0)
		nurseComp = math.Round((b.TotalBiaya - refundAmt) * 0.7) // 70% of penalty compensates departing nurse
	}

	now := models.NowRFC3339()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses pembatalan.")
		return
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		UPDATE bookings SET status = 'cancelled', cancel_reason = ?, cancelled_by = ?, refund_amount = ?, nurse_compensation = ?, medical_access_revoked = 1, updated_at = ?
		WHERE pemesanan_id = ?`,
		strings.TrimSpace(req.Reason), role, refundAmt, nurseComp, now, bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal membatalkan pesanan.")
		return
	}

	if refundAmt > 0 {
		_, _ = tx.Exec(`UPDATE payments SET status = 'partial_refund', refunded_at = ? WHERE pemesanan_id = ? AND status = 'paid'`, now, bookingID)
		_, _ = tx.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'refund', ?, ?, ?)`,
			bookingID, -refundAmt, fmt.Sprintf("Pengembalian dana pembatalan %s", b.BookingCode), now)
	}
	if nurseComp > 0 && b.PerawatUserID != nil && b.PerawatID != nil {
		_, _ = tx.Exec(`UPDATE nurses SET saldo = saldo + ? WHERE perawat_id = ?`, nurseComp, *b.PerawatID)
		_, _ = tx.Exec(`UPDATE wallets SET balance = balance + ?, updated_at = ? WHERE user_id = ?`, nurseComp, now, *b.PerawatUserID)
		var wid int64
		if tx.QueryRow(`SELECT wallet_id FROM wallets WHERE user_id = ?`, *b.PerawatUserID).Scan(&wid) == nil {
			_, _ = tx.Exec(`INSERT INTO wallet_transactions (wallet_id, booking_id, type, amount, description, created_at) VALUES (?, ?, 'compensation', ?, ?, ?)`,
				wid, bookingID, nurseComp, fmt.Sprintf("Kompensasi pembatalan perjalanan %s", b.BookingCode), now)
		}
		_, _ = tx.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'nurse_payout', ?, ?, ?)`,
			bookingID, -nurseComp, fmt.Sprintf("Kompensasi perawat pembatalan %s", b.BookingCode), now)
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan pembatalan.")
		return
	}

	if b.PerawatUserID != nil {
		s.notifyUser(*b.PerawatUserID, "Pesanan Dibatalkan", fmt.Sprintf("Pesanan %s dibatalkan.", b.BookingCode), "booking", bookingID)
	}
	s.notifyUser(b.PasienUserID, "Pesanan Dibatalkan", fmt.Sprintf("Pesanan %s dibatalkan. Pengembalian dana: Rp %.0f.", b.BookingCode, refundAmt), "booking", bookingID)
	s.logAudit(uid, "booking", fmt.Sprintf("%d", bookingID), "cancel_booking", b.Status, models.BookingCancelled)

	updated, _ := s.loadBooking(bookingID, uid, role)
	writeJSON(w, http.StatusOK, updated)
}

// SubmitRating allows a patient to rate a completed service (FR-74, FR-75).
func (s *Server) SubmitRating(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Nilai    int    `json:"nilai"`
		Komentar string `json:"komentar"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Nilai < 1 || req.Nilai > 5 {
		writeError(w, http.StatusBadRequest, "Nilai rating harus antara 1 sampai 5.")
		return
	}

	b, err := s.loadBooking(bookingID, uid, models.RolePasien)
	if err != nil || b.PasienUserID != uid {
		writeError(w, http.StatusNotFound, "Pesanan tidak ditemukan.")
		return
	}
	if b.Status != models.BookingCompleted || b.PerawatID == nil {
		writeError(w, http.StatusBadRequest, "Penilaian hanya dapat diberikan setelah layanan selesai.")
		return
	}

	now := models.NowRFC3339()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses ulasan.")
		return
	}
	defer tx.Rollback()

	_, err = tx.Exec(`INSERT INTO ratings (pemesanan_id, pasien_id, perawat_id, nilai, komentar, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		bookingID, b.PasienID, *b.PerawatID, req.Nilai, strings.TrimSpace(req.Komentar), now)
	if err != nil {
		writeError(w, http.StatusConflict, "Pesanan ini sudah pernah diberi ulasan.")
		return
	}

	_, _ = tx.Exec(`
		UPDATE nurses SET
			rating_avg = (SELECT ROUND(AVG(nilai), 2) FROM ratings WHERE perawat_id = ?),
			rating_count = (SELECT COUNT(*) FROM ratings WHERE perawat_id = ?)
		WHERE perawat_id = ?`, *b.PerawatID, *b.PerawatID, *b.PerawatID)

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan penilaian.")
		return
	}

	if b.PerawatUserID != nil {
		s.notifyUser(*b.PerawatUserID, "Ulasan Baru Diterima", fmt.Sprintf("Anda menerima penilaian %d bintang untuk pesanan %s.", req.Nilai, b.BookingCode), "booking", bookingID)
	}
	updated, _ := s.loadBooking(bookingID, uid, models.RolePasien)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) loadBooking(bookingID, viewerUID int64, viewerRole string) (*models.Booking, error) {
	var b models.Booking
	var encSnap string
	var perawatID, medRecID sql.NullInt64
	var perawatUID sql.NullInt64
	var perawatName, perawatSTR sql.NullString
	var perawatRating sql.NullFloat64
	var specialInt, medRevoked int

	err := s.DB.QueryRow(`
		SELECT b.pemesanan_id, b.booking_code, b.pasien_id, pu.user_id, pu.nama, pu.phone,
		       b.perawat_id, nu.user_id, nu.nama, n.rating_avg, n.str_number,
		       b.package_id, sp.name, sp.category, b.medical_record_id, b.patient_snapshot_enc,
		       b.duration_type, b.duration_value, b.scheduled_start_at, b.scheduled_end_at,
		       b.lokasi, b.lat, b.lng, b.distance_km, b.base_price, b.medical_surcharge, b.platform_fee, b.total_biaya, b.nurse_share_amount,
		       b.status, b.eta_minutes, b.cancel_reason, b.cancelled_by, b.refund_amount, b.nurse_compensation, b.medical_access_revoked,
		       b.special_condition, b.notes, b.created_at, b.updated_at
		FROM bookings b
		JOIN patients p ON p.pasien_id = b.pasien_id
		JOIN users pu ON pu.user_id = p.user_id
		JOIN service_packages sp ON sp.package_id = b.package_id
		LEFT JOIN nurses n ON n.perawat_id = b.perawat_id
		LEFT JOIN users nu ON nu.user_id = n.user_id
		WHERE b.pemesanan_id = ?`, bookingID).
		Scan(&b.PemesananID, &b.BookingCode, &b.PasienID, &b.PasienUserID, &b.PasienName, &b.PasienPhone,
			&perawatID, &perawatUID, &perawatName, &perawatRating, &perawatSTR,
			&b.PackageID, &b.PackageName, &b.PackageCategory, &medRecID, &encSnap,
			&b.DurationType, &b.DurationValue, &b.ScheduledStartAt, &b.ScheduledEndAt,
			&b.Lokasi, &b.Lat, &b.Lng, &b.DistanceKM, &b.BasePrice, &b.MedicalSurcharge, &b.PlatformFee, &b.TotalBiaya, &b.NurseShareAmount,
			&b.Status, &b.ETAMinutes, &b.CancelReason, &b.CancelledBy, &b.RefundAmount, &b.NurseCompensation, &medRevoked,
			&specialInt, &b.Notes, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}

	if perawatID.Valid {
		v := perawatID.Int64
		b.PerawatID = &v
	}
	if perawatUID.Valid {
		v := perawatUID.Int64
		b.PerawatUserID = &v
	}
	b.PerawatName = perawatName.String
	b.PerawatRating = perawatRating.Float64
	b.PerawatSTR = perawatSTR.String
	if medRecID.Valid {
		v := medRecID.Int64
		b.MedicalRecordID = &v
	}
	b.SpecialCondition = specialInt == 1
	b.MedicalAccessRevoked = medRevoked == 1

	// 2.4.3 & FR-60: Nurses can only view PHI while actively assigned and access is not revoked
	canViewPHI := false
	if viewerRole == models.RolePasien && viewerUID == b.PasienUserID {
		canViewPHI = true
	} else if viewerRole == models.RoleAdmin || viewerRole == models.RoleSuperAdmin {
		canViewPHI = true
	} else if viewerRole == models.RolePerawat && b.PerawatUserID != nil && *b.PerawatUserID == viewerUID {
		if !b.MedicalAccessRevoked && b.Status != models.BookingCompleted && b.Status != models.BookingCancelled && b.Status != models.BookingRejected {
			canViewPHI = true
		}
	}

	if canViewPHI && encSnap != "" {
		if plain, dErr := crypto.DecryptPHI(encSnap, s.Cfg.PHIEncryptionKey); dErr == nil {
			var snap models.PatientMedicalRecord
			if json.Unmarshal([]byte(plain), &snap) == nil {
				b.PatientSnapshot = &snap
			}
		}
	}

	// Load latest payment
	var pay models.Payment
	if s.DB.QueryRow(`
		SELECT pembayaran_id, pemesanan_id, metode, expected_amount, paid_amount, status, payment_code, paid_at, refunded_at, created_at
		FROM payments WHERE pemesanan_id = ? ORDER BY pembayaran_id DESC LIMIT 1`, bookingID).
		Scan(&pay.PembayaranID, &pay.PemesananID, &pay.Metode, &pay.ExpectedAmount, &pay.PaidAmount, &pay.Status, &pay.PaymentCode, &pay.PaidAt, &pay.RefundedAt, &pay.CreatedAt) == nil {
		b.Payment = &pay
	}

	// Load rating if exists
	var rat models.Rating
	if s.DB.QueryRow(`SELECT rating_id, pemesanan_id, pasien_id, perawat_id, nilai, komentar, created_at FROM ratings WHERE pemesanan_id = ?`, bookingID).
		Scan(&rat.RatingID, &rat.PemesananID, &rat.PasienID, &rat.PerawatID, &rat.Nilai, &rat.Komentar, &rat.CreatedAt) == nil {
		b.Rating = &rat
	}

	return &b, nil
}
