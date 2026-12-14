package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/crypto"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
)

// ListPackages returns active homecare service packages for Smart Booking (FR-31, FR-32).
func (s *Server) ListPackages(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`
		SELECT package_id, code, name, category, description, hourly_rate, daily_rate, recovery_package_rate, min_hours, included_actions, is_active
		FROM service_packages WHERE is_active = 1 ORDER BY package_id ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat paket layanan.")
		return
	}
	defer rows.Close()

	var list []models.ServicePackage
	for rows.Next() {
		var p models.ServicePackage
		var actsJSON string
		var activeInt int
		if err := rows.Scan(&p.PackageID, &p.Code, &p.Name, &p.Category, &p.Description, &p.HourlyRate, &p.DailyRate, &p.RecoveryPackageRate, &p.MinHours, &actsJSON, &activeInt); err == nil {
			_ = json.Unmarshal([]byte(actsJSON), &p.IncludedActions)
			p.IsActive = activeInt == 1
			list = append(list, p)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// CalculateQuote computes transparent pricing for Smart Booking (FR-32).
func (s *Server) CalculateQuote(w http.ResponseWriter, r *http.Request) {
	pkgID, _ := strconv.ParseInt(r.URL.Query().Get("package_id"), 10, 64)
	durType := r.URL.Query().Get("duration_type")
	durVal, _ := strconv.Atoi(r.URL.Query().Get("duration_value"))
	special := r.URL.Query().Get("special_condition") == "true"

	quote, err := s.computeQuote(pkgID, durType, durVal, special)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, quote)
}

func (s *Server) computeQuote(pkgID int64, durType string, durVal int, special bool) (*models.PriceQuote, error) {
	var pkg models.ServicePackage
	err := s.DB.QueryRow(`SELECT package_id, name, hourly_rate, daily_rate, recovery_package_rate, min_hours FROM service_packages WHERE package_id = ? AND is_active = 1`, pkgID).
		Scan(&pkg.PackageID, &pkg.Name, &pkg.HourlyRate, &pkg.DailyRate, &pkg.RecoveryPackageRate, &pkg.MinHours)
	if err != nil {
		return nil, fmt.Errorf("paket layanan tidak ditemukan")
	}
	if durVal <= 0 {
		durVal = 1
	}

	var base float64
	switch durType {
	case "hourly":
		if durVal < pkg.MinHours {
			durVal = pkg.MinHours
		}
		base = pkg.HourlyRate * float64(durVal)
	case "daily":
		base = pkg.DailyRate * float64(durVal)
	case "recovery":
		base = pkg.RecoveryPackageRate * float64(durVal)
	default:
		return nil, fmt.Errorf("tipe durasi harus hourly, daily, atau recovery")
	}

	var surcharge float64
	if special {
		if durType == "recovery" {
			surcharge = 150000
		} else {
			surcharge = 35000
		}
	}

	platformFee := 15000.0
	policy := s.getCompanyPolicy()
	nurseShare := (base + surcharge) * (policy.NurseSharePct / 100.0)
	total := base + surcharge + platformFee

	return &models.PriceQuote{
		PackageID:        pkg.PackageID,
		PackageName:      pkg.Name,
		DurationType:     durType,
		DurationValue:    durVal,
		BasePrice:        base,
		MedicalSurcharge: surcharge,
		PlatformFee:      platformFee,
		TotalBiaya:       total,
		NurseShareAmount: nurseShare,
	}, nil
}

// ListVerifiedNurses returns verified & available nurses within radius (FR-16, FR-33, 2.4.3).
func (s *Server) ListVerifiedNurses(w http.ResponseWriter, r *http.Request) {
	latStr := r.URL.Query().Get("lat")
	lngStr := r.URL.Query().Get("lng")
	specFilter := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("category")))
	hasCoords := latStr != "" && lngStr != ""
	lat, _ := strconv.ParseFloat(latStr, 64)
	lng, _ := strconv.ParseFloat(lngStr, 64)
	policy := s.getCompanyPolicy()

	rows, err := s.DB.Query(`
		SELECT n.perawat_id, n.user_id, u.nama, u.photo_url, n.str_number, n.str_expiry, n.sipp_number,
		       n.specialization, n.bio, n.experience_years, n.status_verifikasi, n.is_available,
		       n.base_address, n.base_lat, n.base_lng, n.service_radius_km, n.rating_avg, n.rating_count
		FROM nurses n
		JOIN users u ON u.user_id = n.user_id
		WHERE n.status_verifikasi = 'verified' AND u.status_akun = 'active' AND n.is_available = 1
		ORDER BY n.rating_avg DESC, n.experience_years DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat daftar perawat.")
		return
	}
	defer rows.Close()

	var nurses []models.Nurse
	for rows.Next() {
		var n models.Nurse
		var avail int
		if err := rows.Scan(&n.PerawatID, &n.UserID, &n.Nama, &n.PhotoURL, &n.STRNumber, &n.STRExpiry, &n.SIPPNumber,
			&n.Specialization, &n.Bio, &n.ExperienceYears, &n.StatusVerifikasi, &avail,
			&n.BaseAddress, &n.BaseLat, &n.BaseLng, &n.ServiceRadiusKM, &n.RatingAvg, &n.RatingCount); err != nil {
			continue
		}
		n.IsAvailable = avail == 1
		if hasCoords {
			dist := haversineKM(lat, lng, n.BaseLat, n.BaseLng)
			maxR := policy.MaxRadiusKM
			if n.ServiceRadiusKM > 0 && n.ServiceRadiusKM < maxR {
				maxR = n.ServiceRadiusKM
			}
			if dist > maxR {
				continue
			}
			n.DistanceKM = dist
		}
		if specFilter != "" && !strings.Contains(strings.ToLower(n.Specialization), specFilter) {
			// Keep all verified nurses unless strict category matches, or boost matching ones
		}
		nurses = append(nurses, n)
	}
	writeJSON(w, http.StatusOK, nurses)
}

// ListMedicalRecords returns decrypted reusable patient medical records owned by the user (Section 1.2 & FR-49).
func (s *Server) ListMedicalRecords(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	rows, err := s.DB.Query(`
		SELECT record_id, user_id, patient_name, age, gender, blood_type, relation, encrypted_medical_data, updated_at, created_at
		FROM patient_medical_records WHERE user_id = ? ORDER BY updated_at DESC`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat rekam medis.")
		return
	}
	defer rows.Close()

	var list []models.PatientMedicalRecord
	for rows.Next() {
		var rec models.PatientMedicalRecord
		var enc string
		if err := rows.Scan(&rec.RecordID, &rec.UserID, &rec.PatientName, &rec.Age, &rec.Gender, &rec.BloodType, &rec.Relation, &enc, &rec.UpdatedAt, &rec.CreatedAt); err != nil {
			continue
		}
		if plain, err := crypto.DecryptPHI(enc, s.Cfg.PHIEncryptionKey); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &rec.MedicalData)
		}
		list = append(list, rec)
	}
	writeJSON(w, http.StatusOK, list)
}

// SaveMedicalRecord creates or updates an encrypted reusable patient medical record (UU PDP + FR-49).
func (s *Server) SaveMedicalRecord(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		RecordID    int64                    `json:"record_id"`
		PatientName string                   `json:"patient_name"`
		Age         int                      `json:"age"`
		Gender      string                   `json:"gender"`
		BloodType   string                   `json:"blood_type"`
		Relation    string                   `json:"relation"`
		MedicalData models.MedicalRecordData `json:"medical_data"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format data tidak valid.")
		return
	}
	if strings.TrimSpace(req.PatientName) == "" || req.Age <= 0 {
		writeError(w, http.StatusBadRequest, "Nama pasien dan usia wajib diisi.")
		return
	}
	if req.Gender == "" {
		req.Gender = "Laki-laki"
	}
	if req.Relation == "" {
		req.Relation = "Keluarga"
	}

	rawMed, _ := json.Marshal(req.MedicalData)
	encMed, err := crypto.EncryptPHI(string(rawMed), s.Cfg.PHIEncryptionKey)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengenkripsi rekam medis.")
		return
	}
	now := models.NowRFC3339()

	var recID int64
	if req.RecordID > 0 {
		res, err := s.DB.Exec(`
			UPDATE patient_medical_records
			SET patient_name = ?, age = ?, gender = ?, blood_type = ?, relation = ?, encrypted_medical_data = ?, updated_at = ?
			WHERE record_id = ? AND user_id = ?`,
			strings.TrimSpace(req.PatientName), req.Age, req.Gender, req.BloodType, req.Relation, encMed, now, req.RecordID, uid)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal memperbarui rekam medis.")
			return
		}
		if rows, _ := res.RowsAffected(); rows == 0 {
			writeError(w, http.StatusNotFound, "Rekam medis tidak ditemukan.")
			return
		}
		recID = req.RecordID
	} else {
		res, err := s.DB.Exec(`
			INSERT INTO patient_medical_records (user_id, patient_name, age, gender, blood_type, relation, encrypted_medical_data, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			uid, strings.TrimSpace(req.PatientName), req.Age, req.Gender, req.BloodType, req.Relation, encMed, now, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Gagal menyimpan rekam medis.")
			return
		}
		recID, _ = res.LastInsertId()
	}

	s.logAudit(uid, "medical_record", fmt.Sprintf("%d", recID), "save", "", req.PatientName)
	writeJSON(w, http.StatusOK, models.PatientMedicalRecord{
		RecordID:    recID,
		UserID:      uid,
		PatientName: strings.TrimSpace(req.PatientName),
		Age:         req.Age,
		Gender:      req.Gender,
		BloodType:   req.BloodType,
		Relation:    req.Relation,
		MedicalData: req.MedicalData,
		UpdatedAt:   now,
		CreatedAt:   now,
	})
}

// DeleteMedicalRecord removes a saved reusable medical record owned by the user.
func (s *Server) DeleteMedicalRecord(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	recID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	res, err := s.DB.Exec(`DELETE FROM patient_medical_records WHERE record_id = ? AND user_id = ?`, recID, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal menghapus rekam medis.")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "Rekam medis tidak ditemukan.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Rekam medis berhasil dihapus."})
}

// ensurePatientProfile guarantees a patient row exists for the given pasien user.
func (s *Server) ensurePatientID(userID int64) (int64, error) {
	var pid int64
	err := s.DB.QueryRow(`SELECT pasien_id FROM patients WHERE user_id = ?`, userID).Scan(&pid)
	if err == sql.ErrNoRows {
		res, iErr := s.DB.Exec(`INSERT INTO patients (user_id) VALUES (?)`, userID)
		if iErr != nil {
			return 0, iErr
		}
		return res.LastInsertId()
	}
	return pid, err
}
