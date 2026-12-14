package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"kindmatecare/backend/internal/crypto"
	"kindmatecare/backend/internal/models"
)

// Seed populates initial realistic data if the database is empty.
func Seed(database *sql.DB, phiKey []byte) error {
	var userCount int
	if err := database.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return fmt.Errorf("check user count: %w", err)
	}
	if userCount > 0 {
		return nil
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	// 1. Company profile & policies
	_, err := database.Exec(`
		INSERT INTO company_profile (
			id, name, tagline, address, phone, email, emergency_hotline,
			cancellation_fee_before_dispatch_pct, cancellation_fee_on_the_way_pct,
			nurse_share_pct, max_radius_km, inactivity_days
		) VALUES (1, ?, ?, ?, ?, ?, ?, 15, 50, 80, 50, 90)`,
		"Kind Mate Care Solutions",
		"Pendampingan Kesehatan Profesional, Aman, dan Bermartabat",
		"Jl. Kemang Raya No. 42, Jakarta Selatan 12730",
		"+62 21 5550 1190",
		"care@kindmatecare.id",
		"119 / +62 811 9000 119",
	)
	if err != nil {
		return fmt.Errorf("seed company profile: %w", err)
	}

	// 2. Service packages (Smart Booking)
	packages := []struct {
		code, name, cat, desc string
		hourly, daily, rec    float64
		minH                  int
		actions               []string
	}{
		{
			code: "KMC-GERIATRI",
			name: "Perawatan Geriatri (Lansia)",
			cat:  "geriatri",
			desc: "Pendampingan menyeluruh bagi lansia: pemantauan tanda vital, manajemen obat harian, bantuan mobilitas, dan pencegahan dekubitus.",
			hourly: 85000, daily: 780000, rec: 4650000, minH: 2,
			actions: []string{"Pemeriksaan Tanda Vital", "Manajemen Obat Oral", "Bantuan Mobilitas & Higienis", "Laporan Logbook Berkala"},
		},
		{
			code: "KMC-PEDIATRI",
			name: "Perawatan Pediatri (Anak & Bayi)",
			cat:  "pediatri",
			desc: "Perawatan lembut untuk bayi dan anak: pemantauan demam, asupan nutrisi, perawatan pasca-imunisasi, serta edukasi orang tua.",
			hourly: 80000, daily: 740000, rec: 4400000, minH: 2,
			actions: []string{"Observasi Suhu & Nadi Anak", "Pemantauan Asupan Cairan", "Perawatan Bayi Baru Lahir", "Logbook Real-Time Keluarga"},
		},
		{
			code: "KMC-DEWASA",
			name: "Pendampingan Medis Dewasa",
			cat:  "dewasa",
			desc: "Layanan keperawatan profesional di rumah bagi pasien dewasa dalam masa pemulihan atau kondisi kronis stabil.",
			hourly: 75000, daily: 700000, rec: 4150000, minH: 2,
			actions: []string{"Monitor Tekanan Darah & SpO2", "Koordinasi Jadwal Terapi", "Edukasi Pola Istirahat & Gizi", "Catatan Perkembangan Harian"},
		},
		{
			code: "KMC-SPESIALIS",
			name: "Perawatan Luka & Pasca Operasi",
			cat:  "spesialisasi",
			desc: "Tindakan perawatan luka steril modern, observasi pasca bedah, serta perawatan kondisi medis khusus oleh perawat tersertifikasi.",
			hourly: 110000, daily: 980000, rec: 5900000, minH: 2,
			actions: []string{"Perawatan Luka Steril", "Observasi Infeksi & Nyeri", "Penggantian Balutan Medis", "Rujukan Darurat Terintegrasi"},
		},
	}

	pkgIDs := make([]int64, 0, len(packages))
	for _, p := range packages {
		actsJSON, _ := json.Marshal(p.actions)
		res, err := database.Exec(`
			INSERT INTO service_packages (code, name, category, description, hourly_rate, daily_rate, recovery_package_rate, min_hours, included_actions, is_active)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
			p.code, p.name, p.cat, p.desc, p.hourly, p.daily, p.rec, p.minH, string(actsJSON),
		)
		if err != nil {
			return fmt.Errorf("seed package %s: %w", p.code, err)
		}
		id, _ := res.LastInsertId()
		pkgIDs = append(pkgIDs, id)
	}

	// 3. Users across all 4 roles
	passHash, err := crypto.HashPassword("KmcPass123!")
	if err != nil {
		return err
	}

	insertUser := func(nama, email, phone, role, status, idText, idVerified string) (int64, error) {
		res, err := database.Exec(`
			INSERT INTO users (nama, email, phone, password_hash, role, status_akun, identity_text, identity_verified, terms_accepted_at, last_active_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			nama, email, phone, passHash, role, status, idText, idVerified, nowStr, nowStr, nowStr, nowStr,
		)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}

	// Pasien user
	pasienUserID, err := insertUser("Sari Wijaya", "sari.wijaya@kmc.id", "081234567801", models.RolePasien, models.AccountActive, "NIK 3174015204880002", "verified")
	if err != nil {
		return err
	}
	resPat, err := database.Exec(`INSERT INTO patients (user_id, alamat, data_medis, lat, lng) VALUES (?, ?, ?, ?, ?)`,
		pasienUserID, "Jl. Dharmawangsa VIII No. 14, Kebayoran Baru, Jakarta Selatan", "Keluarga Wijaya", -6.2567, 106.8012)
	if err != nil {
		return err
	}
	pasienID, _ := resPat.LastInsertId()

	// Reusable encrypted medical records for Ibu Sari (UU PDP No. 27/2022)
	med1, _ := json.Marshal(models.MedicalRecordData{
		MedicalHistory:   "Hipertensi terkontrol sejak 2019, pemulihan pasca stroke ringan (2025)",
		Allergies:        "Alergi Penisilin",
		CurrentCond:      "Membutuhkan bantuan berjalan dan kontrol tekanan darah pagi/sore",
		Medications:      "Amlodipine 5mg (pagi), Aspirin 80mg (siang)",
		CarePreferences:  "Lebih nyaman dengan perawat wanita, komunikasi pelan dan sabar",
		EmergencyContact: "Ibu Sari Wijaya - 081234567801",
	})
	encMed1, _ := crypto.EncryptPHI(string(med1), phiKey)
	resMR1, err := database.Exec(`
		INSERT INTO patient_medical_records (user_id, patient_name, age, gender, blood_type, relation, encrypted_medical_data, created_at, updated_at)
		VALUES (?, ?, 72, 'Laki-laki', 'O', 'Ayah Kandung', ?, ?, ?)`,
		pasienUserID, "Bapak Hendra Wijaya", encMed1, nowStr, nowStr)
	if err != nil {
		return err
	}
	mr1ID, _ := resMR1.LastInsertId()

	med2, _ := json.Marshal(models.MedicalRecordData{
		MedicalHistory:   "Riwayat asma ringan saat cuaca dingin",
		Allergies:        "Debu dan makanan laut tertentu",
		CurrentCond:      "Pemulihan demam hari ke-3, perlu observasi suhu & asupan cairan",
		Medications:      "Paracetamol sirup sesuai dosis bila demam > 38°C",
		CarePreferences:  "Pendekatan ramah anak, tidak terburu-buru",
		EmergencyContact: "Ibu Sari Wijaya - 081234567801",
	})
	encMed2, _ := crypto.EncryptPHI(string(med2), phiKey)
	_, err = database.Exec(`
		INSERT INTO patient_medical_records (user_id, patient_name, age, gender, blood_type, relation, encrypted_medical_data, created_at, updated_at)
		VALUES (?, ?, 4, 'Laki-laki', 'A', 'Anak', ?, ?, ?)`,
		pasienUserID, "Ananda Raka Wijaya", encMed2, nowStr, nowStr)
	if err != nil {
		return err
	}

	// Perawat 1 (Verified)
	nurse1UID, err := insertUser("Ns. Ratna Kusuma, S.Kep", "ners.ratna@kmc.id", "081234567802", models.RolePerawat, models.AccountActive, "NIK 3174026501920004", "verified")
	if err != nil {
		return err
	}
	resN1, err := database.Exec(`
		INSERT INTO nurses (user_id, str_number, str_expiry, sipp_number, specialization, bio, experience_years, str_doc_url, ijazah_doc_url, sertifikat_doc_url, status_verifikasi, verification_note, saldo, is_available, base_address, base_lat, base_lng, service_radius_km, rating_avg, rating_count)
		VALUES (?, 'STR-3174-2029-88412', '2029-08-31', 'SIPP-DKI-2025-1102', 'Geriatri & Perawatan Luka', 'Perawat klinis berpengalaman 7 tahun menangani pendampingan lansia pasca stroke dan perawatan luka steril di rumah.', 7, '/uploads/sample-str-ratna.png', '/uploads/sample-ijazah-ratna.png', '/uploads/sample-cert-ratna.png', 'verified', 'Dokumen STR dan SIPP tervalidasi KTKI.', 1450000, 1, 'Cilandak, Jakarta Selatan', -6.2881, 106.7985, 50.0, 4.9, 1)
	`, nurse1UID)
	if err != nil {
		return err
	}
	nurse1ID, _ := resN1.LastInsertId()
	resW1, _ := database.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 1450000, ?)`, nurse1UID, nowStr)
	w1ID, _ := resW1.LastInsertId()
	_, _ = database.Exec(`INSERT INTO wallet_transactions (wallet_id, type, amount, description, created_at) VALUES (?, 'earning', 1450000, 'Akumulasi jasa pendampingan terverifikasi', ?)`, w1ID, nowStr)

	// Perawat 2 (Verified)
	nurse2UID, err := insertUser("Ns. Dimas Pratama, S.Kep", "ners.dimas@kmc.id", "081234567803", models.RolePerawat, models.AccountActive, "NIK 3174051409940001", "verified")
	if err != nil {
		return err
	}
	resN2, err := database.Exec(`
		INSERT INTO nurses (user_id, str_number, str_expiry, sipp_number, specialization, bio, experience_years, str_doc_url, ijazah_doc_url, sertifikat_doc_url, status_verifikasi, verification_note, saldo, is_available, base_address, base_lat, base_lng, service_radius_km, rating_avg, rating_count)
		VALUES (?, 'STR-3174-2028-44901', '2028-11-30', 'SIPP-DKI-2024-0983', 'Pediatri & Pendampingan Dewasa', 'Fokus pada pemulihan pasien dewasa, pemantauan terapi obat, serta perawatan anak di rumah dengan pendekatan komunikatif.', 5, '/uploads/sample-str-dimas.png', '/uploads/sample-ijazah-dimas.png', '/uploads/sample-cert-dimas.png', 'verified', 'Dokumen lengkap dan aktif.', 820000, 1, 'Tebet, Jakarta Selatan', -6.2297, 106.8565, 50.0, 4.8, 12)
	`, nurse2UID)
	if err != nil {
		return err
	}
	nurse2ID, _ := resN2.LastInsertId()
	resW2, _ := database.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 820000, ?)`, nurse2UID, nowStr)
	w2ID, _ := resW2.LastInsertId()
	_, _ = database.Exec(`INSERT INTO wallet_transactions (wallet_id, type, amount, description, created_at) VALUES (?, 'earning', 820000, 'Pendapatan layanan bulan berjalan', ?)`, w2ID, nowStr)

	// Perawat 3 (Pending Verification for HR Center demo)
	nurse3UID, err := insertUser("Bidan Nadia Putri, A.Md.Keb", "ners.nadia@kmc.id", "081234567804", models.RolePerawat, models.AccountActive, "NIK 3275024807960003", "pending")
	if err != nil {
		return err
	}
	_, err = database.Exec(`
		INSERT INTO nurses (user_id, str_number, str_expiry, sipp_number, specialization, bio, experience_years, str_doc_url, ijazah_doc_url, sertifikat_doc_url, status_verifikasi, verification_note, saldo, is_available, base_address, base_lat, base_lng, service_radius_km, rating_avg, rating_count)
		VALUES (?, 'STR-3275-2029-19204', '2029-05-20', 'SIPB-BKS-2025-0412', 'Ibu & Bayi (Pediatri)', 'Bidan terlatih dalam perawatan pasca persalinan dan pendampingan bayi baru lahir di rumah.', 4, '/uploads/sample-str-nadia.png', '/uploads/sample-ijazah-nadia.png', '/uploads/sample-cert-nadia.png', 'pending', 'Menunggu verifikasi berkas oleh Admin HR.', 0, 1, 'Bekasi Selatan', -6.2474, 106.9924, 50.0, 0, 0)
	`, nurse3UID)
	if err != nil {
		return err
	}
	_, _ = database.Exec(`INSERT INTO wallets (user_id, balance, updated_at) VALUES (?, 0, ?)`, nurse3UID, nowStr)

	// Admin user
	adminUID, err := insertUser("Rizky Ramadhan", "admin@kmc.id", "081234567805", models.RoleAdmin, models.AccountActive, "NIK 3174011203900008", "verified")
	if err != nil {
		return err
	}
	encKK, _ := crypto.EncryptPHI("3174011203900001", phiKey)
	encKTP, _ := crypto.EncryptPHI("3174011203900008", phiKey)
	_, err = database.Exec(`INSERT INTO admin_profiles (user_id, no_kk_enc, no_ktp_enc, alamat, verified_at) VALUES (?, ?, ?, ?, ?)`,
		adminUID, encKK, encKTP, "Kantor Operasional KMC Kemang, Jakarta Selatan", nowStr)
	if err != nil {
		return err
	}

	// Superadmin / Owner user
	ownerUID, err := insertUser("Dr. Clara Hartono, MARS", "owner@kmc.id", "081234567806", models.RoleSuperAdmin, models.AccountActive, "NIK 3174015508850001", "verified")
	if err != nil {
		return err
	}
	encOwnerKK, _ := crypto.EncryptPHI("3174015508850002", phiKey)
	encOwnerKTP, _ := crypto.EncryptPHI("3174015508850001", phiKey)
	_, _ = database.Exec(`INSERT INTO admin_profiles (user_id, no_kk_enc, no_ktp_enc, alamat, verified_at) VALUES (?, ?, ?, ?, ?)`,
		ownerUID, encOwnerKK, encOwnerKTP, "Kantor Pusat Kind Mate Care", nowStr)

	// 4. Sample Bookings (Completed + Active In Progress + Pending Nurse)
	snapPayload, _ := json.Marshal(models.PatientMedicalRecord{
		RecordID:    mr1ID,
		UserID:      pasienUserID,
		PatientName: "Bapak Hendra Wijaya",
		Age:         72,
		Gender:      "Laki-laki",
		BloodType:   "O",
		Relation:    "Ayah Kandung",
		MedicalData: models.MedicalRecordData{
			MedicalHistory:   "Hipertensi terkontrol sejak 2019, pemulihan pasca stroke ringan (2025)",
			Allergies:        "Alergi Penisilin",
			CurrentCond:      "Membutuhkan bantuan berjalan dan kontrol tekanan darah pagi/sore",
			Medications:      "Amlodipine 5mg (pagi), Aspirin 80mg (siang)",
			CarePreferences:  "Lebih nyaman dengan perawat wanita, komunikasi pelan dan sabar",
			EmergencyContact: "Ibu Sari Wijaya - 081234567801",
		},
	})
	encSnap, _ := crypto.EncryptPHI(string(snapPayload), phiKey)

	// Booking 1: Completed with Rating, Payment, Ledger & Care Log
	pastStart := now.Add(-48 * time.Hour).Format(time.RFC3339)
	pastEnd := now.Add(-42 * time.Hour).Format(time.RFC3339)
	resB1, err := database.Exec(`
		INSERT INTO bookings (
			booking_code, pasien_id, perawat_id, package_id, medical_record_id, patient_snapshot_enc,
			duration_type, duration_value, scheduled_start_at, scheduled_end_at,
			lokasi, lat, lng, distance_km, base_price, medical_surcharge, platform_fee, total_biaya, nurse_share_amount,
			status, eta_minutes, medical_access_revoked, notes, created_at, updated_at
		) VALUES ('KMC-2026-001', ?, ?, ?, ?, ?, 'hourly', 6, ?, ?, 'Jl. Dharmawangsa VIII No. 14, Kebayoran Baru', -6.2567, 106.8012, 3.6, 510000, 0, 15000, 525000, 408000, 'completed', 0, 1, 'Kontrol tekanan darah pagi dan latihan gerak ringan', ?, ?)`,
		pasienID, nurse1ID, pkgIDs[0], mr1ID, encSnap, pastStart, pastEnd, pastStart, pastEnd)
	if err != nil {
		return err
	}
	b1ID, _ := resB1.LastInsertId()
	_, _ = database.Exec(`INSERT INTO payments (pemesanan_id, metode, expected_amount, paid_amount, status, payment_code, paid_at, created_at) VALUES (?, 'va_bca', 525000, 525000, 'paid', 'VA-BCA-992817', ?, ?)`, b1ID, pastStart, pastStart)
	_, _ = database.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'income', 525000, 'Pembayaran KMC-2026-001', ?)`, b1ID, pastStart)
	_, _ = database.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'nurse_payout', 408000, 'Alokasi jasa perawat KMC-2026-001', ?)`, b1ID, pastEnd)
	_, _ = database.Exec(`INSERT INTO ratings (pemesanan_id, pasien_id, perawat_id, nilai, komentar, created_at) VALUES (?, ?, ?, 5, 'Ns. Ratna sangat sabar dan komunikatif, laporan tanda vital sangat rapi.', ?)`, b1ID, pasienID, nurse1ID, pastEnd)
	_, _ = database.Exec(`INSERT INTO care_logs (pemesanan_id, perawat_id, blood_pressure, heart_rate, temperature, oxygen_saturation, nutrition_intake, activity_summary, clinical_notes, recorded_at, created_at) VALUES (?, ?, '128/80', 76, '36.6', 98, 'Bubur tim 1 porsi habis, air putih 500ml', 'Latihan ROM pasif & jalan perlahan 10 menit', 'Pasien kooperatif, tidak ada keluhan pusing.', ?, ?)`, b1ID, nurse1ID, pastEnd, pastEnd)

	// Booking 2: Active In Progress (so user immediately experiences live monitoring, chat, logbook & emergency button)
	activeStart := now.Add(-1 * time.Hour).Format(time.RFC3339)
	activeEnd := now.Add(5 * time.Hour).Format(time.RFC3339)
	resB2, err := database.Exec(`
		INSERT INTO bookings (
			booking_code, pasien_id, perawat_id, package_id, medical_record_id, patient_snapshot_enc,
			duration_type, duration_value, scheduled_start_at, scheduled_end_at,
			lokasi, lat, lng, distance_km, base_price, medical_surcharge, platform_fee, total_biaya, nurse_share_amount,
			status, eta_minutes, medical_access_revoked, notes, created_at, updated_at
		) VALUES ('KMC-2026-002', ?, ?, ?, ?, ?, 'hourly', 6, ?, ?, 'Jl. Dharmawangsa VIII No. 14, Kebayoran Baru', -6.2567, 106.8012, 3.6, 510000, 0, 15000, 525000, 408000, 'in_progress', 0, 0, 'Pendampingan minum obat siang dan observasi kondisi umum', ?, ?)`,
		pasienID, nurse1ID, pkgIDs[0], mr1ID, encSnap, activeStart, activeEnd, activeStart, nowStr)
	if err != nil {
		return err
	}
	b2ID, _ := resB2.LastInsertId()
	_, _ = database.Exec(`INSERT INTO payments (pemesanan_id, metode, expected_amount, paid_amount, status, payment_code, paid_at, created_at) VALUES (?, 'qris', 525000, 525000, 'paid', 'QRIS-KMC-002', ?, ?)`, b2ID, activeStart, activeStart)
	_, _ = database.Exec(`INSERT INTO company_ledger (booking_id, entry_type, amount, description, created_at) VALUES (?, 'income', 525000, 'Pembayaran KMC-2026-002', ?)`, b2ID, activeStart)
	_, _ = database.Exec(`INSERT INTO care_logs (pemesanan_id, perawat_id, blood_pressure, heart_rate, temperature, oxygen_saturation, nutrition_intake, activity_summary, clinical_notes, recorded_at, created_at) VALUES (?, ?, '130/82', 78, '36.7', 98, 'Teh hangat & roti gandum, obat pagi sudah diminum', 'Tensi pagi stabil, pasien beristirahat dengan nyaman', 'Akan evaluasi ulang tekanan darah pukul 15.00.', ?, ?)`, b2ID, nurse1ID, nowStr, nowStr)
	_, _ = database.Exec(`INSERT INTO chats (pemesanan_id, sender_user_id, pesan, waktu) VALUES (?, ?, 'Selamat siang Ibu Sari, saya sudah di lokasi dan baru saja memeriksa tekanan darah Bapak Hendra (130/82 mmHg).', ?)`, b2ID, nurse1UID, activeStart)
	_, _ = database.Exec(`INSERT INTO chats (pemesanan_id, sender_user_id, pesan, waktu) VALUES (?, ?, 'Baik Sus, terima kasih. Mohon kabari ya jika obat siang sudah diminum.', ?)`, b2ID, pasienUserID, nowStr)

	// Booking 3: Pending Nurse acceptance (for Perawat 2 / Nurse Marketplace)
	futStart := now.Add(24 * time.Hour).Format(time.RFC3339)
	futEnd := now.Add(28 * time.Hour).Format(time.RFC3339)
	_, err = database.Exec(`
		INSERT INTO bookings (
			booking_code, pasien_id, perawat_id, package_id, medical_record_id, patient_snapshot_enc,
			duration_type, duration_value, scheduled_start_at, scheduled_end_at,
			lokasi, lat, lng, distance_km, base_price, medical_surcharge, platform_fee, total_biaya, nurse_share_amount,
			status, eta_minutes, medical_access_revoked, notes, created_at, updated_at
		) VALUES ('KMC-2026-003', ?, ?, ?, ?, ?, 'hourly', 4, ?, ?, 'Jl. Dharmawangsa VIII No. 14, Kebayoran Baru', -6.2567, 106.8012, 6.8, 320000, 0, 15000, 335000, 256000, 'pending_nurse', 0, 0, 'Pendampingan anak saat demam ringan', ?, ?)`,
		pasienID, nurse2ID, pkgIDs[1], mr1ID, encSnap, futStart, futEnd, nowStr, nowStr)
	if err != nil {
		return err
	}

	// 5. Educational Health Articles (FR-26, FR-27, FR-66, FR-67)
	articles := []struct {
		judul, kat, ringkasan, isi, author string
		likes                              int
	}{
		{
			judul:     "Panduan Praktis Memantau Tekanan Darah Lansia di Rumah",
			kat:       "Geriatri",
			ringkasan: "Cara mengukur tekanan darah yang akurat serta tanda peringatan kapan keluarga perlu menghubungi tenaga medis.",
			isi:       "Pemantauan tekanan darah secara rutin di rumah membantu mencegah komplikasi kardiovaskular pada lansia. Pastikan pasien duduk tenang selama 5 menit sebelum pengukuran, letakkan lengan sejajar jantung, dan catat hasil di waktu yang konsisten setiap pagi dan sore.\n\nMelalui logbook digital Kind Mate Care, setiap catatan tanda vital tersimpan rapi sehingga dokter keluarga dapat mengevaluasi efektivitas terapi obat dengan lebih akurat.",
			author:    "Dr. Clara Hartono, MARS",
			likes:     24,
		},
		{
			judul:     "Menjaga Hidrasi dan Asupan Gizi Anak Saat Pemulihan Demam",
			kat:       "Pediatri",
			ringkasan: "Strategi pemberian cairan dan makanan porsi kecil tapi sering agar anak tidak dehidrasi selama masa pemulihan.",
			isi:       "Saat anak mengalami demam, kebutuhan cairan tubuh meningkat akibat penguapan panas. Berikan cairan dalam porsi kecil namun sering seperti air putih, kuah sup hangat, atau oralit bila diperlukan.\n\nPerhatikan tanda bahaya seperti anak tampak sangat lemas, bibir kering, atau frekuensi buang air kecil berkurang drastis. Pendampingan perawat anak di rumah membantu keluarga melakukan observasi secara tenang dan terukur.",
			author:    "Ns. Dimas Pratama, S.Kep",
			likes:     19,
		},
		{
			judul:     "Perawatan Luka Pasca Operasi yang Steril dan Aman di Rumah",
			kat:       "Pemulihan",
			ringkasan: "Langkah penting menjaga area luka tetap kering, mengenali gejala infeksi dini, dan jadwal ganti balutan.",
			isi:       "Perawatan luka pasca operasi di rumah memerlukan prinsip sterilitas yang ketat. Hindari membuka perban tanpa tangan yang bersih atau alat steril. Tanda infeksi yang harus diwaspadai meliputi kemerahan yang meluas, pembengkakan, keluarnya cairan keruh, atau demam.\n\nTenaga perawat tersertifikasi dengan STR dan SIPP aktif memastikan proses penggantian balutan mengikuti standar Kementerian Kesehatan.",
			author:    "Ns. Ratna Kusuma, S.Kep",
			likes:     31,
		},
		{
			judul:     "Mengenal Hak Privasi Data Medis Keluarga di Era Digital",
			kat:       "Kesehatan Umum",
			ringkasan: "Bagaimana enkripsi rekam medis elektronik melindungi kerahasiaan data pasien sesuai UU PDP No. 27 Tahun 2022.",
			isi:       "Data kesehatan merupakan data pribadi yang bersifat spesifik dan dilindungi secara ketat oleh Undang-Undang Pelindungan Data Pribadi. Setiap riwayat alergi, diagnosis, hingga catatan perawatan hanya boleh diakses oleh tenaga kesehatan yang sedang bertugas secara sah.\n\nSetelah masa layanan berakhir, akses perawat terhadap catatan medis pasien secara otomatis dicabut untuk menjaga martabat dan privasi keluarga.",
			author:    "Tim Kepatuhan Kind Mate Care",
			likes:     15,
		},
	}

	for _, a := range articles {
		resA, err := database.Exec(`
			INSERT INTO articles (created_by, judul, kategori, ringkasan, isi, author_name, likes_count, tanggal)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			ownerUID, a.judul, a.kat, a.ringkasan, a.isi, a.author, a.likes, nowStr,
		)
		if err != nil {
			return err
		}
		aid, _ := resA.LastInsertId()
		_, _ = database.Exec(`INSERT INTO article_comments (artikel_id, user_id, isi, created_at) VALUES (?, ?, 'Artikelnya sangat membantu keluarga kami memahami perawatan di rumah.', ?)`, aid, pasienUserID, nowStr)
	}

	// 6. Initial Notifications & Support Ticket
	_, _ = database.Exec(`INSERT INTO notifications (user_id, title, body, type, reference_id, is_read, created_at) VALUES (?, 'Layanan Sedang Berlangsung', 'Ns. Ratna Kusuma telah mengisi catatan logbook terbaru untuk Bapak Hendra Wijaya.', 'booking', ?, 0, ?)`, pasienUserID, b2ID, nowStr)
	_, _ = database.Exec(`INSERT INTO notifications (user_id, title, body, type, reference_id, is_read, created_at) VALUES (?, 'Permintaan Layanan Baru', 'Ibu Sari Wijaya mengajukan pemesanan KMC-2026-003. Silakan tinjau detail pesanan.', 'booking', 3, 0, ?)`, nurse2UID, nowStr)
	_, _ = database.Exec(`INSERT INTO support_tickets (user_id, category, subject, message, status, admin_reply, created_at, updated_at) VALUES (?, 'question', 'Jadwal Ulang Pendampingan Mingguan', 'Apakah jadwal pendampingan Paket Sembuh bisa digeser 1 jam lebih pagi?', 'resolved', 'Bisa Ibu Sari, silakan ajukan perubahan minimal 4 jam sebelum sesi dimulai melalui menu bantuan atau hubungi admin.', ?, ?)`, pasienUserID, nowStr, nowStr)

	return nil
}
