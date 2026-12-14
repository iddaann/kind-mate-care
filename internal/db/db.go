package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Open initializes the SQLite connection, ensures parent folder exists,
// enables foreign keys + WAL mode, and applies schema migrations.
func Open(databasePath string) (*sql.DB, error) {
	if databasePath != ":memory:" {
		dir := filepath.Dir(databasePath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	dsn := databasePath
	if databasePath != ":memory:" {
		dsn = databasePath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	}

	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	if databasePath == ":memory:" {
		database.SetMaxOpenConns(1)
	}

	if _, err := database.Exec(`PRAGMA foreign_keys = ON;`); err != nil {
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}

	if err := migrate(database); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}

	return database, nil
}

func migrate(db *sql.DB) error {
	schema := `
CREATE TABLE IF NOT EXISTS users (
	user_id INTEGER PRIMARY KEY AUTOINCREMENT,
	nama TEXT NOT NULL,
	email TEXT NOT NULL UNIQUE,
	phone TEXT DEFAULT '',
	password_hash TEXT NOT NULL,
	google_id TEXT DEFAULT '',
	role TEXT NOT NULL CHECK(role IN ('pasien','perawat','admin','superadmin')),
	status_akun TEXT NOT NULL DEFAULT 'pending_identity' CHECK(status_akun IN ('active','inactive','pending_identity','suspended')),
	photo_url TEXT DEFAULT '',
	identity_text TEXT DEFAULT '',
	identity_doc_url TEXT DEFAULT '',
	identity_verified TEXT NOT NULL DEFAULT 'pending' CHECK(identity_verified IN ('pending','verified','rejected')),
	terms_accepted_at TEXT DEFAULT '',
	last_active_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS patients (
	pasien_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL UNIQUE REFERENCES users(user_id) ON DELETE CASCADE,
	alamat TEXT DEFAULT '',
	data_medis TEXT DEFAULT '',
	lat REAL DEFAULT -6.2088,
	lng REAL DEFAULT 106.8456
);

CREATE TABLE IF NOT EXISTS patient_medical_records (
	record_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	patient_name TEXT NOT NULL,
	age INTEGER NOT NULL,
	gender TEXT NOT NULL,
	blood_type TEXT DEFAULT '-',
	relation TEXT DEFAULT 'Diri Sendiri',
	encrypted_medical_data TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS nurses (
	perawat_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL UNIQUE REFERENCES users(user_id) ON DELETE CASCADE,
	str_number TEXT DEFAULT '',
	str_expiry TEXT DEFAULT '',
	sipp_number TEXT DEFAULT '',
	specialization TEXT DEFAULT 'Perawat Umum',
	bio TEXT DEFAULT '',
	experience_years INTEGER DEFAULT 1,
	str_doc_url TEXT DEFAULT '',
	ijazah_doc_url TEXT DEFAULT '',
	sertifikat_doc_url TEXT DEFAULT '',
	status_verifikasi TEXT NOT NULL DEFAULT 'pending' CHECK(status_verifikasi IN ('pending','verified','rejected')),
	verification_note TEXT DEFAULT '',
	saldo REAL NOT NULL DEFAULT 0,
	is_available INTEGER NOT NULL DEFAULT 1,
	base_address TEXT DEFAULT 'Jakarta Selatan',
	base_lat REAL DEFAULT -6.2615,
	base_lng REAL DEFAULT 106.8106,
	service_radius_km REAL DEFAULT 50.0,
	rating_avg REAL NOT NULL DEFAULT 0,
	rating_count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS admin_profiles (
	admin_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL UNIQUE REFERENCES users(user_id) ON DELETE CASCADE,
	no_kk_enc TEXT DEFAULT '',
	no_ktp_enc TEXT DEFAULT '',
	alamat TEXT DEFAULT '',
	verified_at TEXT DEFAULT ''
);

CREATE TABLE IF NOT EXISTS service_packages (
	package_id INTEGER PRIMARY KEY AUTOINCREMENT,
	code TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	category TEXT NOT NULL CHECK(category IN ('geriatri','pediatri','dewasa','spesialisasi')),
	description TEXT NOT NULL,
	hourly_rate REAL NOT NULL,
	daily_rate REAL NOT NULL,
	recovery_package_rate REAL NOT NULL,
	min_hours INTEGER NOT NULL DEFAULT 2,
	included_actions TEXT NOT NULL DEFAULT '[]',
	is_active INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS bookings (
	pemesanan_id INTEGER PRIMARY KEY AUTOINCREMENT,
	booking_code TEXT NOT NULL UNIQUE,
	pasien_id INTEGER NOT NULL REFERENCES patients(pasien_id) ON DELETE CASCADE,
	perawat_id INTEGER REFERENCES nurses(perawat_id) ON DELETE SET NULL,
	package_id INTEGER NOT NULL REFERENCES service_packages(package_id),
	medical_record_id INTEGER REFERENCES patient_medical_records(record_id) ON DELETE SET NULL,
	patient_snapshot_enc TEXT NOT NULL,
	duration_type TEXT NOT NULL CHECK(duration_type IN ('hourly','daily','recovery')),
	duration_value INTEGER NOT NULL,
	scheduled_start_at TEXT NOT NULL,
	scheduled_end_at TEXT NOT NULL,
	lokasi TEXT NOT NULL,
	lat REAL NOT NULL,
	lng REAL NOT NULL,
	distance_km REAL NOT NULL DEFAULT 0,
	base_price REAL NOT NULL,
	medical_surcharge REAL NOT NULL DEFAULT 0,
	platform_fee REAL NOT NULL DEFAULT 0,
	total_biaya REAL NOT NULL,
	nurse_share_amount REAL NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('pending_nurse','rejected','accepted','paid','on_the_way','in_progress','completed','cancelled')),
	eta_minutes INTEGER NOT NULL DEFAULT 0,
	cancel_reason TEXT DEFAULT '',
	cancelled_by TEXT DEFAULT '',
	refund_amount REAL NOT NULL DEFAULT 0,
	nurse_compensation REAL NOT NULL DEFAULT 0,
	medical_access_revoked INTEGER NOT NULL DEFAULT 0,
	special_condition INTEGER NOT NULL DEFAULT 0,
	notes TEXT DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS payments (
	pembayaran_id INTEGER PRIMARY KEY AUTOINCREMENT,
	pemesanan_id INTEGER NOT NULL REFERENCES bookings(pemesanan_id) ON DELETE CASCADE,
	metode TEXT NOT NULL,
	expected_amount REAL NOT NULL,
	paid_amount REAL NOT NULL DEFAULT 0,
	status TEXT NOT NULL CHECK(status IN ('pending','paid','rejected_amount_mismatch','refunded','partial_refund')),
	payment_code TEXT NOT NULL,
	paid_at TEXT DEFAULT '',
	refunded_at TEXT DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS wallets (
	wallet_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL UNIQUE REFERENCES users(user_id) ON DELETE CASCADE,
	balance REAL NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS wallet_transactions (
	tx_id INTEGER PRIMARY KEY AUTOINCREMENT,
	wallet_id INTEGER NOT NULL REFERENCES wallets(wallet_id) ON DELETE CASCADE,
	booking_id INTEGER REFERENCES bookings(pemesanan_id) ON DELETE SET NULL,
	type TEXT NOT NULL CHECK(type IN ('earning','withdrawal','compensation','refund')),
	amount REAL NOT NULL,
	description TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS withdrawals (
	withdrawal_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	amount REAL NOT NULL,
	method TEXT NOT NULL,
	account_number TEXT NOT NULL,
	account_name TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'completed' CHECK(status IN ('pending','completed','rejected')),
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS company_ledger (
	ledger_id INTEGER PRIMARY KEY AUTOINCREMENT,
	booking_id INTEGER REFERENCES bookings(pemesanan_id) ON DELETE SET NULL,
	entry_type TEXT NOT NULL CHECK(entry_type IN ('income','nurse_payout','refund','fee')),
	amount REAL NOT NULL,
	description TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS care_logs (
	log_id INTEGER PRIMARY KEY AUTOINCREMENT,
	pemesanan_id INTEGER NOT NULL REFERENCES bookings(pemesanan_id) ON DELETE CASCADE,
	perawat_id INTEGER NOT NULL REFERENCES nurses(perawat_id) ON DELETE CASCADE,
	blood_pressure TEXT NOT NULL,
	heart_rate INTEGER NOT NULL,
	temperature TEXT NOT NULL,
	oxygen_saturation INTEGER NOT NULL,
	nutrition_intake TEXT DEFAULT '',
	activity_summary TEXT DEFAULT '',
	clinical_notes TEXT DEFAULT '',
	client_local_id TEXT DEFAULT '',
	recorded_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_care_logs_client_local_id ON care_logs(pemesanan_id, client_local_id) WHERE client_local_id != '';

CREATE TABLE IF NOT EXISTS emergency_alerts (
	alert_id INTEGER PRIMARY KEY AUTOINCREMENT,
	pemesanan_id INTEGER NOT NULL REFERENCES bookings(pemesanan_id) ON DELETE CASCADE,
	perawat_id INTEGER NOT NULL REFERENCES nurses(perawat_id) ON DELETE CASCADE,
	severity TEXT NOT NULL DEFAULT 'high',
	description TEXT NOT NULL,
	location_text TEXT NOT NULL,
	nearest_hospital TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open','acknowledged','resolved')),
	created_at TEXT NOT NULL,
	resolved_at TEXT DEFAULT ''
);

CREATE TABLE IF NOT EXISTS chats (
	chat_id INTEGER PRIMARY KEY AUTOINCREMENT,
	pemesanan_id INTEGER NOT NULL REFERENCES bookings(pemesanan_id) ON DELETE CASCADE,
	sender_user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	pesan TEXT NOT NULL,
	waktu TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ratings (
	rating_id INTEGER PRIMARY KEY AUTOINCREMENT,
	pemesanan_id INTEGER NOT NULL UNIQUE REFERENCES bookings(pemesanan_id) ON DELETE CASCADE,
	pasien_id INTEGER NOT NULL REFERENCES patients(pasien_id) ON DELETE CASCADE,
	perawat_id INTEGER NOT NULL REFERENCES nurses(perawat_id) ON DELETE CASCADE,
	nilai INTEGER NOT NULL CHECK(nilai >= 1 AND nilai <= 5),
	komentar TEXT DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS articles (
	artikel_id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_by INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	judul TEXT NOT NULL,
	kategori TEXT NOT NULL DEFAULT 'Kesehatan Umum',
	ringkasan TEXT NOT NULL,
	isi TEXT NOT NULL,
	author_name TEXT NOT NULL,
	likes_count INTEGER NOT NULL DEFAULT 0,
	tanggal TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS article_likes (
	artikel_id INTEGER NOT NULL REFERENCES articles(artikel_id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	PRIMARY KEY (artikel_id, user_id)
);

CREATE TABLE IF NOT EXISTS article_comments (
	comment_id INTEGER PRIMARY KEY AUTOINCREMENT,
	artikel_id INTEGER NOT NULL REFERENCES articles(artikel_id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	isi TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS notifications (
	notification_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	type TEXT NOT NULL,
	reference_id INTEGER DEFAULT 0,
	is_read INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS support_tickets (
	ticket_id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(user_id) ON DELETE CASCADE,
	category TEXT NOT NULL CHECK(category IN ('complaint','question','technical')),
	subject TEXT NOT NULL,
	message TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'open' CHECK(status IN ('open','in_review','resolved')),
	admin_reply TEXT DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS company_profile (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	name TEXT NOT NULL,
	tagline TEXT NOT NULL,
	address TEXT NOT NULL,
	phone TEXT NOT NULL,
	email TEXT NOT NULL,
	emergency_hotline TEXT NOT NULL,
	cancellation_fee_before_dispatch_pct REAL NOT NULL DEFAULT 15,
	cancellation_fee_on_the_way_pct REAL NOT NULL DEFAULT 50,
	nurse_share_pct REAL NOT NULL DEFAULT 80,
	max_radius_km REAL NOT NULL DEFAULT 50,
	inactivity_days INTEGER NOT NULL DEFAULT 90
);

CREATE TABLE IF NOT EXISTS auth_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER REFERENCES users(user_id) ON DELETE SET NULL,
	email TEXT NOT NULL,
	event TEXT NOT NULL,
	success INTEGER NOT NULL,
	detail TEXT DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_user_id INTEGER NOT NULL,
	entity_type TEXT NOT NULL,
	entity_id TEXT NOT NULL,
	action TEXT NOT NULL,
	old_value TEXT DEFAULT '',
	new_value TEXT DEFAULT '',
	created_at TEXT NOT NULL
);
`
	_, err := db.Exec(schema)
	return err
}
