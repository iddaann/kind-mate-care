package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kindmatecare/backend/internal/crypto"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
)

type registerRequest struct {
	Nama         string `json:"nama"`
	Email        string `json:"email"`
	Phone        string `json:"phone"`
	Password     string `json:"password"`
	Role         string `json:"role"` // pasien | perawat
	AcceptTerms  bool   `json:"accept_terms"`
	IdentityText string `json:"identity_text"`
	IdentityDoc  string `json:"identity_doc"`
	Alamat       string `json:"alamat"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type googleAuthRequest struct {
	Email       string `json:"email"`
	Nama        string `json:"nama"`
	GoogleID    string `json:"google_id"`
	IDToken     string `json:"id_token"`
	Role        string `json:"role"`
	AcceptTerms bool   `json:"accept_terms"`
}

// GetLegalInfo returns Terms & Conditions and Privacy Policy (FR-30, FR-36, UU PDP No. 27/2022).
func (s *Server) GetLegalInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"terms_title": "Syarat & Ketentuan Layanan Kind Mate Care Solutions",
		"terms_body": "1. Kind Mate Care menyediakan platform penghubung layanan pendampingan kesehatan homecare oleh tenaga kesehatan terverifikasi (STR & SIPP aktif).\n" +
			"2. Layanan difokuskan pada pendampingan dan tindakan keperawatan dasar sesuai SOP. Tindakan operatif atau gawat darurat berat menjadi wewenang Rumah Sakit rujukan.\n" +
			"3. Pembatalan setelah pembayaran dikenakan biaya administrasi (15% sebelum keberangkatan, 50% saat tenaga medis dalam perjalanan).\n" +
			"4. Batas jarak layanan fase awal maksimal 50 KM dari titik operasional mitra.\n" +
			"5. Percakapan chat ditutup otomatis saat masa layanan berakhir demi menjaga privasi kedua belah pihak.",
		"privacy_title": "Kebijakan Privasi & Pelindungan Data Pribadi (UU PDP No. 27 Tahun 2022)",
		"privacy_body": "1. Seluruh Data Kesehatan Pribadi (PHI) dan identitas pengguna dienkripsi menggunakan standar AES-256-GCM dan disimpan di server dalam wilayah yurisdiksi Indonesia.\n" +
			"2. Rekam medis pasien hanya dapat diakses oleh perawat yang sedang bertugas pada pesanan aktif.\n" +
			"3. Setelah kontrak layanan selesai atau dibatalkan, akses perawat terhadap data medis pasien dicabut secara otomatis.\n" +
			"4. Pengguna berhak melihat, memperbarui, dan mengajukan penghapusan data pribadi sesuai ketentuan peraturan perundang-undangan.",
		"updated_at": "2026-01-15",
	})
}

// Register creates a new patient or caregiver account (FR-01, FR-02, FR-03, FR-13, FR-30).
func (s *Server) Register(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	req.Nama = strings.TrimSpace(req.Nama)
	if req.Nama == "" || req.Email == "" || len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "Nama, email, dan kata sandi (min. 6 karakter) wajib diisi.")
		return
	}
	if !req.AcceptTerms {
		writeError(w, http.StatusBadRequest, "Anda wajib menyetujui Syarat & Ketentuan serta Kebijakan Privasi sebelum mendaftar.")
		return
	}
	if req.Role == "" {
		req.Role = models.RolePasien
	}
	if req.Role != models.RolePasien && req.Role != models.RolePerawat {
		writeError(w, http.StatusBadRequest, "Pendaftaran mandiri hanya tersedia untuk peran Pasien atau Perawat.")
		return
	}

	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memproses kata sandi.")
		return
	}

	docURL, err := s.saveBase64Upload("id", req.IdentityDoc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Dokumen identitas tidak valid.")
		return
	}

	statusAkun := models.AccountPendingIdentity
	idVerified := "pending"
	if strings.TrimSpace(req.IdentityText) != "" && docURL != "" {
		statusAkun = models.AccountActive
	}

	now := models.NowRFC3339()
	tx, err := s.DB.Begin()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memulai transaksi database.")
		return
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		INSERT INTO users (nama, email, phone, password_hash, role, status_akun, identity_text, identity_doc_url, identity_verified, terms_accepted_at, last_active_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		req.Nama, req.Email, strings.TrimSpace(req.Phone), hash, req.Role, statusAkun,
		strings.TrimSpace(req.IdentityText), docURL, idVerified, now, now, now, now,
	)
	if err != nil {
		s.logAuth(nil, req.Email, "register", false, err.Error())
		writeError(w, http.StatusConflict, "Email sudah terdaftar. Silakan masuk atau gunakan email lain.")
		return
	}
	uid, _ := res.LastInsertId()

	if req.Role == models.RolePasien {
		_, err = tx.Exec(`INSERT INTO patients (user_id, alamat, data_medis) VALUES (?, ?, '')`, uid, strings.TrimSpace(req.Alamat))
	} else {
		_, err = tx.Exec(`INSERT INTO nurses (user_id, status_verifikasi, base_address) VALUES (?, 'pending', ?)`, uid, strings.TrimSpace(req.Alamat))
		if err == nil {
			_, err = tx.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 0, ?)`, uid, now)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan profil peran pengguna.")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan pendaftaran.")
		return
	}

	s.logAuth(&uid, req.Email, "register", true, "role="+req.Role)
	token, err := middleware.GenerateToken(s.Cfg.JWTSecret, uid, req.Role, req.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal membuat sesi.")
		return
	}

	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": token,
		"user":  user,
	})
}

// Login authenticates an existing user and logs the attempt (FR-18, FR-22, FR-24).
func (s *Server) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	if email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "Email dan kata sandi wajib diisi.")
		return
	}

	var uid int64
	var passHash, role, statusAkun, lastActive string
	err := s.DB.QueryRow(`SELECT user_id, password_hash, role, status_akun, last_active_at FROM users WHERE email = ?`, email).
		Scan(&uid, &passHash, &role, &statusAkun, &lastActive)
	if err == sql.ErrNoRows || !crypto.CheckPassword(req.Password, passHash) {
		var logUID *int64
		if err == nil {
			logUID = &uid
		}
		s.logAuth(logUID, email, "login", false, "invalid_credentials")
		writeError(w, http.StatusUnauthorized, "Email atau kata sandi salah.")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Terjadi kesalahan sistem.")
		return
	}

	// Check inactivity threshold (FR-17)
	policy := s.getCompanyPolicy()
	if statusAkun == models.AccountActive && policy.InactivityDays > 0 {
		if parsed, pErr := time.Parse(time.RFC3339, lastActive); pErr == nil {
			if time.Since(parsed) > time.Duration(policy.InactivityDays)*24*time.Hour {
				_, _ = s.DB.Exec(`UPDATE users SET status_akun = 'inactive', updated_at = ? WHERE user_id = ?`, models.NowRFC3339(), uid)
				statusAkun = models.AccountInactive
			}
		}
	}

	if statusAkun == models.AccountInactive || statusAkun == models.AccountSuspended {
		s.logAuth(&uid, email, "login", false, "account_"+statusAkun)
		writeError(w, http.StatusForbidden, "Akun Anda berstatus nonaktif ("+statusAkun+"). Gunakan fitur Pulihkan Akun untuk mengaktifkan kembali.")
		return
	}

	_, _ = s.DB.Exec(`UPDATE users SET last_active_at = ?, updated_at = ? WHERE user_id = ?`, models.NowRFC3339(), models.NowRFC3339(), uid)
	s.logAuth(&uid, email, "login", true, "role="+role)

	token, err := middleware.GenerateToken(s.Cfg.JWTSecret, uid, role, email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal membuat token autentikasi.")
		return
	}
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user":  user,
	})
}

// GoogleAuth supports registration/sign-in with Google account (FR-01).
// Verifies Google ID Token via Google's tokeninfo endpoint when provided, or handles configured dev flow cleanly.
func (s *Server) GoogleAuth(w http.ResponseWriter, r *http.Request) {
	var req googleAuthRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}

	email := strings.TrimSpace(strings.ToLower(req.Email))
	nama := strings.TrimSpace(req.Nama)
	googleID := strings.TrimSpace(req.GoogleID)

	if req.IDToken != "" {
		// Verify real Google ID token when supplied from mobile client
		resp, err := http.Get("https://oauth2.googleapis.com/tokeninfo?id_token=" + req.IDToken)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var info struct {
					Email string `json:"email"`
					Name  string `json:"name"`
					Sub   string `json:"sub"`
					Aud   string `json:"aud"`
				}
				if json.NewDecoder(resp.Body).Decode(&info) == nil && info.Email != "" {
					if s.Cfg.GoogleClientID == "" || info.Aud == s.Cfg.GoogleClientID {
						email = strings.ToLower(info.Email)
						if info.Name != "" {
							nama = info.Name
						}
						googleID = info.Sub
					}
				}
			}
		}
	}

	if email == "" {
		writeError(w, http.StatusBadRequest, "Email akun Google diperlukan.")
		return
	}
	if nama == "" {
		nama = strings.Split(email, "@")[0]
	}
	if googleID == "" {
		googleID = "google:" + email
	}

	var uid int64
	var role, statusAkun string
	err := s.DB.QueryRow(`SELECT user_id, role, status_akun FROM users WHERE email = ?`, email).Scan(&uid, &role, &statusAkun)
	if err == sql.ErrNoRows {
		if !req.AcceptTerms {
			writeError(w, http.StatusBadRequest, "Pengguna baru wajib menyetujui Syarat & Ketentuan terlebih dahulu.")
			return
		}
		role = req.Role
		if role != models.RolePasien && role != models.RolePerawat {
			role = models.RolePasien
		}
		now := models.NowRFC3339()
		randHash, _ := crypto.HashPassword("google-oauth-" + googleID + "-" + now)
		tx, err := s.DB.Begin()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal membuat akun Google.")
			return
		}
		defer tx.Rollback()

		res, err := tx.Exec(`
			INSERT INTO users (nama, email, password_hash, google_id, role, status_akun, identity_verified, terms_accepted_at, last_active_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'pending_identity', 'pending', ?, ?, ?, ?)`,
			nama, email, randHash, googleID, role, now, now, now, now,
		)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal menyimpan akun Google.")
			return
		}
		uid, _ = res.LastInsertId()
		if role == models.RolePasien {
			_, _ = tx.Exec(`INSERT INTO patients (user_id) VALUES (?)`, uid)
		} else {
			_, _ = tx.Exec(`INSERT INTO nurses (user_id, status_verifikasi) VALUES (?, 'pending')`, uid)
			_, _ = tx.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 0, ?)`, uid, now)
		}
		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal menyelesaikan registrasi Google.")
			return
		}
		statusAkun = models.AccountPendingIdentity
		s.logAuth(&uid, email, "google_register", true, "role="+role)
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memeriksa akun Google.")
		return
	} else {
		if statusAkun == models.AccountInactive || statusAkun == models.AccountSuspended {
			s.logAuth(&uid, email, "google_login", false, "account_"+statusAkun)
			writeError(w, http.StatusForbidden, "Akun dinonaktifkan. Silakan pulihkan akun terlebih dahulu.")
			return
		}
		_, _ = s.DB.Exec(`UPDATE users SET google_id = ?, last_active_at = ? WHERE user_id = ?`, googleID, models.NowRFC3339(), uid)
		s.logAuth(&uid, email, "google_login", true, "role="+role)
	}

	token, err := middleware.GenerateToken(s.Cfg.JWTSecret, uid, role, email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal membuat token.")
		return
	}
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token,
		"user":  user,
	})
}

// RecoverAccount reactivates an inactive account after verifying email and password (FR-23).
func (s *Server) RecoverAccount(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	email := strings.TrimSpace(strings.ToLower(req.Email))
	var uid int64
	var passHash, statusAkun, role string
	err := s.DB.QueryRow(`SELECT user_id, password_hash, status_akun, role FROM users WHERE email = ?`, email).
		Scan(&uid, &passHash, &statusAkun, &role)
	if err != nil || !crypto.CheckPassword(req.Password, passHash) {
		s.logAuth(nil, email, "account_recovery", false, "invalid_credentials")
		writeError(w, http.StatusUnauthorized, "Verifikasi email dan kata sandi gagal.")
		return
	}
	if statusAkun == models.AccountSuspended {
		writeError(w, http.StatusForbidden, "Akun ditangguhkan oleh administrator dan tidak dapat dipulihkan secara mandiri.")
		return
	}

	now := models.NowRFC3339()
	_, _ = s.DB.Exec(`UPDATE users SET status_akun = 'active', last_active_at = ?, updated_at = ? WHERE user_id = ?`, now, now, uid)
	s.logAuth(&uid, email, "account_recovery", true, "reactivated")
	s.logAudit(uid, "user", fmt.Sprintf("%d", uid), "recover_account", statusAkun, models.AccountActive)

	token, _ := middleware.GenerateToken(s.Cfg.JWTSecret, uid, role, email)
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, map[string]any{
		"message": "Akun berhasil dipulihkan.",
		"token":   token,
		"user":    user,
	})
}

// Logout records authentication logout activity (FR-21, FR-24).
func (s *Server) Logout(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	email, _ := r.Context().Value(middleware.CtxEmail).(string)
	s.logAuth(&uid, email, "logout", true, "user_logout")
	writeJSON(w, http.StatusOK, map[string]string{"message": "Berhasil keluar dari sistem."})
}

// GetMe returns the authenticated user's profile and role-specific details (FR-29).
func (s *Server) GetMe(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	user, err := s.loadUserByID(uid)
	if err != nil {
		writeError(w, http.StatusNotFound, "Profil pengguna tidak ditemukan.")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// SubmitIdentity completes mandatory text + image identity input before entering main app (FR-02).
func (s *Server) SubmitIdentity(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		IdentityText string `json:"identity_text"`
		IdentityDoc  string `json:"identity_doc"`
		Photo        string `json:"photo"`
		Alamat       string `json:"alamat"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	if strings.TrimSpace(req.IdentityText) == "" || strings.TrimSpace(req.IdentityDoc) == "" {
		writeError(w, http.StatusBadRequest, "Identitas teks (NIK/KTP) dan gambar identitas wajib dilengkapi.")
		return
	}

	docURL, err := s.saveBase64Upload("identity", req.IdentityDoc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Gambar identitas tidak valid.")
		return
	}
	photoURL, _ := s.saveBase64Upload("avatar", req.Photo)

	now := models.NowRFC3339()
	if photoURL != "" {
		_, err = s.DB.Exec(`
			UPDATE users SET identity_text = ?, identity_doc_url = ?, photo_url = ?, status_akun = 'active', updated_at = ?
			WHERE user_id = ?`,
			strings.TrimSpace(req.IdentityText), docURL, photoURL, now, uid)
	} else {
		_, err = s.DB.Exec(`
			UPDATE users SET identity_text = ?, identity_doc_url = ?, status_akun = 'active', updated_at = ?
			WHERE user_id = ?`,
			strings.TrimSpace(req.IdentityText), docURL, now, uid)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menyimpan identitas.")
		return
	}
	if strings.TrimSpace(req.Alamat) != "" {
		_, _ = s.DB.Exec(`UPDATE patients SET alamat = ? WHERE user_id = ?`, strings.TrimSpace(req.Alamat), uid)
		_, _ = s.DB.Exec(`UPDATE nurses SET base_address = ? WHERE user_id = ?`, strings.TrimSpace(req.Alamat), uid)
	}

	s.logAudit(uid, "user", fmt.Sprintf("%d", uid), "submit_identity", "", "identity_submitted")
	user, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, user)
}

// UpdateProfile updates user's editable profile fields (FR-04).
func (s *Server) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		Nama   string `json:"nama"`
		Phone  string `json:"phone"`
		Alamat string `json:"alamat"`
		Photo  string `json:"photo"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	oldUser, err := s.loadUserByID(uid)
	if err != nil {
		writeError(w, http.StatusNotFound, "Pengguna tidak ditemukan.")
		return
	}

	nama := strings.TrimSpace(req.Nama)
	if nama == "" {
		nama = oldUser.Nama
	}
	phone := strings.TrimSpace(req.Phone)
	photoURL := oldUser.PhotoURL
	if strings.TrimSpace(req.Photo) != "" {
		if saved, err := s.saveBase64Upload("avatar", req.Photo); err == nil && saved != "" {
			photoURL = saved
		}
	}

	now := models.NowRFC3339()
	_, err = s.DB.Exec(`UPDATE users SET nama = ?, phone = ?, photo_url = ?, updated_at = ? WHERE user_id = ?`,
		nama, phone, photoURL, now, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memperbarui profil.")
		return
	}

	if strings.TrimSpace(req.Alamat) != "" {
		_, _ = s.DB.Exec(`UPDATE patients SET alamat = ? WHERE user_id = ?`, strings.TrimSpace(req.Alamat), uid)
		_, _ = s.DB.Exec(`UPDATE nurses SET base_address = ? WHERE user_id = ?`, strings.TrimSpace(req.Alamat), uid)
	}

	s.logAudit(uid, "user", fmt.Sprintf("%d", uid), "update_profile", oldUser.Nama, nama)
	updated, _ := s.loadUserByID(uid)
	writeJSON(w, http.StatusOK, updated)
}

// UploadFile handles multipart/form-data or base64 file uploads.
func (s *Server) UploadFile(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(10 << 20); err == nil {
		file, header, err := r.FormFile("file")
		if err == nil {
			defer file.Close()
			if err := os.MkdirAll(s.Cfg.UploadDir, 0o755); err != nil {
				writeError(w, http.StatusInternalServerError, "Gagal menyiapkan penyimpanan.")
				return
			}
			ext := filepath.Ext(header.Filename)
			if ext == "" {
				ext = ".png"
			}
			filename := fmt.Sprintf("doc-%d%s", time.Now().UnixNano(), ext)
			dst, err := os.Create(filepath.Join(s.Cfg.UploadDir, filename))
			if err != nil {
				writeError(w, http.StatusInternalServerError, "Gagal menyimpan berkas.")
				return
			}
			defer dst.Close()
			if _, err := io.Copy(dst, file); err != nil {
				writeError(w, http.StatusInternalServerError, "Gagal menulis berkas.")
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"url": "/uploads/" + filename})
			return
		}
	}

	var req struct {
		Prefix string `json:"prefix"`
		Data   string `json:"data"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Data == "" {
		writeError(w, http.StatusBadRequest, "Berkas tidak ditemukan.")
		return
	}
	if req.Prefix == "" {
		req.Prefix = "doc"
	}
	url, err := s.saveBase64Upload(req.Prefix, req.Data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

func (s *Server) loadUserByID(uid int64) (*models.User, error) {
	var u models.User
	err := s.DB.QueryRow(`
		SELECT user_id, nama, email, phone, role, status_akun, photo_url, identity_text, identity_doc_url, identity_verified, terms_accepted_at, last_active_at, created_at
		FROM users WHERE user_id = ?`, uid).
		Scan(&u.ID, &u.Nama, &u.Email, &u.Phone, &u.Role, &u.StatusAkun, &u.PhotoURL,
			&u.IdentityText, &u.IdentityDocURL, &u.IdentityVerified, &u.TermsAcceptedAt, &u.LastActiveAt, &u.CreatedAt)
	if err != nil {
		return nil, err
	}

	switch u.Role {
	case models.RolePasien:
		var p models.Patient
		if s.DB.QueryRow(`SELECT pasien_id, user_id, alamat, data_medis, lat, lng FROM patients WHERE user_id = ?`, uid).
			Scan(&p.PasienID, &p.UserID, &p.Alamat, &p.DataMedis, &p.Lat, &p.Lng) == nil {
			u.PatientProfile = &p
		}
	case models.RolePerawat:
		var n models.Nurse
		var avail int
		if s.DB.QueryRow(`
			SELECT perawat_id, user_id, str_number, str_expiry, sipp_number, specialization, bio, experience_years,
			       str_doc_url, ijazah_doc_url, sertifikat_doc_url, status_verifikasi, verification_note,
			       saldo, is_available, base_address, base_lat, base_lng, service_radius_km, rating_avg, rating_count
			FROM nurses WHERE user_id = ?`, uid).
			Scan(&n.PerawatID, &n.UserID, &n.STRNumber, &n.STRExpiry, &n.SIPPNumber, &n.Specialization, &n.Bio, &n.ExperienceYears,
				&n.STRDocURL, &n.IjazahDocURL, &n.SertifikatDocURL, &n.StatusVerifikasi, &n.VerificationNote,
				&n.Saldo, &avail, &n.BaseAddress, &n.BaseLat, &n.BaseLng, &n.ServiceRadiusKM, &n.RatingAvg, &n.RatingCount) == nil {
			n.IsAvailable = avail == 1
			n.Nama = u.Nama
			n.PhotoURL = u.PhotoURL
			u.NurseProfile = &n
		}
	case models.RoleAdmin, models.RoleSuperAdmin:
		var ap models.AdminProf
		var kkEnc, ktpEnc string
		if s.DB.QueryRow(`SELECT admin_id, user_id, no_kk_enc, no_ktp_enc, alamat, verified_at FROM admin_profiles WHERE user_id = ?`, uid).
			Scan(&ap.AdminID, &ap.UserID, &kkEnc, &ktpEnc, &ap.Alamat, &ap.VerifiedAt) == nil {
			ap.NoKK, _ = crypto.DecryptPHI(kkEnc, s.Cfg.PHIEncryptionKey)
			ap.NoKTP, _ = crypto.DecryptPHI(ktpEnc, s.Cfg.PHIEncryptionKey)
			u.AdminProfile = &ap
		}
	}
	return &u, nil
}
