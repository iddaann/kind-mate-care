package models

import "time"

// Role constants matching SRS FR-13.
const (
	RolePasien     = "pasien"
	RolePerawat    = "perawat"
	RoleAdmin      = "admin"
	RoleSuperAdmin = "superadmin"
)

// Account status constants.
const (
	AccountActive          = "active"
	AccountInactive        = "inactive"
	AccountPendingIdentity = "pending_identity"
	AccountSuspended       = "suspended"
)

// Booking status constants.
const (
	BookingPendingNurse = "pending_nurse"
	BookingRejected     = "rejected"
	BookingAccepted     = "accepted"
	BookingPaid         = "paid"
	BookingOnTheWay     = "on_the_way"
	BookingInProgress   = "in_progress"
	BookingCompleted    = "completed"
	BookingCancelled    = "cancelled"
)

type User struct {
	ID               int64     `json:"user_id"`
	Nama             string    `json:"nama"`
	Email            string    `json:"email"`
	Phone            string    `json:"phone"`
	Role             string    `json:"role"`
	StatusAkun       string    `json:"status_akun"`
	PhotoURL         string    `json:"photo_url"`
	IdentityText     string    `json:"identity_text"`
	IdentityDocURL   string    `json:"identity_doc_url"`
	IdentityVerified string    `json:"identity_verified"`
	TermsAcceptedAt  string    `json:"terms_accepted_at,omitempty"`
	LastActiveAt     string    `json:"last_active_at"`
	CreatedAt        string    `json:"created_at"`
	NurseProfile     *Nurse    `json:"nurse_profile,omitempty"`
	PatientProfile   *Patient  `json:"patient_profile,omitempty"`
	AdminProfile     *AdminProf `json:"admin_profile,omitempty"`
}

type Patient struct {
	PasienID  int64   `json:"pasien_id"`
	UserID    int64   `json:"user_id"`
	Alamat    string  `json:"alamat"`
	DataMedis string  `json:"data_medis"`
	Lat       float64 `json:"lat"`
	Lng       float64 `json:"lng"`
}

type MedicalRecordData struct {
	MedicalHistory  string `json:"medical_history"`
	Allergies       string `json:"allergies"`
	CurrentCond     string `json:"current_condition"`
	Medications     string `json:"medications"`
	CarePreferences string `json:"care_preferences"`
	EmergencyContact string `json:"emergency_contact"`
}

type PatientMedicalRecord struct {
	RecordID    int64             `json:"record_id"`
	UserID      int64             `json:"user_id"`
	PatientName string            `json:"patient_name"`
	Age         int               `json:"age"`
	Gender      string            `json:"gender"`
	BloodType   string            `json:"blood_type"`
	Relation    string            `json:"relation"`
	MedicalData MedicalRecordData `json:"medical_data"`
	UpdatedAt   string            `json:"updated_at"`
	CreatedAt   string            `json:"created_at"`
}

type Nurse struct {
	PerawatID        int64   `json:"perawat_id"`
	UserID           int64   `json:"user_id"`
	Nama             string  `json:"nama,omitempty"`
	PhotoURL         string  `json:"photo_url,omitempty"`
	STRNumber        string  `json:"str_number"`
	STRExpiry        string  `json:"str_expiry"`
	SIPPNumber       string  `json:"sipp_number"`
	Specialization   string  `json:"specialization"`
	Bio              string  `json:"bio"`
	ExperienceYears  int     `json:"experience_years"`
	STRDocURL        string  `json:"str_doc_url"`
	IjazahDocURL     string  `json:"ijazah_doc_url"`
	SertifikatDocURL string  `json:"sertifikat_doc_url"`
	StatusVerifikasi string  `json:"status_verifikasi"`
	VerificationNote string  `json:"verification_note"`
	Saldo            float64 `json:"saldo"`
	IsAvailable      bool    `json:"is_available"`
	BaseAddress      string  `json:"base_address"`
	BaseLat          float64 `json:"base_lat"`
	BaseLng          float64 `json:"base_lng"`
	ServiceRadiusKM  float64 `json:"service_radius_km"`
	RatingAvg        float64 `json:"rating_avg"`
	RatingCount      int     `json:"rating_count"`
	DistanceKM       float64 `json:"distance_km,omitempty"`
}

type AdminProf struct {
	AdminID    int64  `json:"admin_id"`
	UserID     int64  `json:"user_id"`
	NoKK       string `json:"no_kk"`
	NoKTP      string `json:"no_ktp"`
	Alamat     string `json:"alamat"`
	VerifiedAt string `json:"verified_at"`
}

type ServicePackage struct {
	PackageID           int64    `json:"package_id"`
	Code                string   `json:"code"`
	Name                string   `json:"name"`
	Category            string   `json:"category"`
	Description         string   `json:"description"`
	HourlyRate          float64  `json:"hourly_rate"`
	DailyRate           float64  `json:"daily_rate"`
	RecoveryPackageRate float64  `json:"recovery_package_rate"`
	MinHours            int      `json:"min_hours"`
	IncludedActions     []string `json:"included_actions"`
	IsActive            bool     `json:"is_active"`
}

type PriceQuote struct {
	PackageID        int64   `json:"package_id"`
	PackageName      string  `json:"package_name"`
	DurationType     string  `json:"duration_type"`
	DurationValue    int     `json:"duration_value"`
	BasePrice        float64 `json:"base_price"`
	MedicalSurcharge float64 `json:"medical_surcharge"`
	PlatformFee      float64 `json:"platform_fee"`
	TotalBiaya       float64 `json:"total_biaya"`
	NurseShareAmount float64 `json:"nurse_share_amount"`
}

type Booking struct {
	PemesananID         int64              `json:"pemesanan_id"`
	BookingCode         string             `json:"booking_code"`
	PasienID            int64              `json:"pasien_id"`
	PasienUserID        int64              `json:"pasien_user_id"`
	PasienName          string             `json:"pasien_name"`
	PasienPhone         string             `json:"pasien_phone,omitempty"`
	PerawatID           *int64             `json:"perawat_id"`
	PerawatUserID       *int64             `json:"perawat_user_id,omitempty"`
	PerawatName         string             `json:"perawat_name,omitempty"`
	PerawatRating       float64            `json:"perawat_rating,omitempty"`
	PerawatSTR          string             `json:"perawat_str,omitempty"`
	PackageID           int64              `json:"package_id"`
	PackageName         string             `json:"package_name"`
	PackageCategory     string             `json:"package_category"`
	MedicalRecordID     *int64             `json:"medical_record_id,omitempty"`
	PatientSnapshot     *PatientMedicalRecord `json:"patient_snapshot,omitempty"`
	DurationType        string             `json:"duration_type"`
	DurationValue       int                `json:"duration_value"`
	ScheduledStartAt    string             `json:"scheduled_start_at"`
	ScheduledEndAt      string             `json:"scheduled_end_at"`
	Lokasi              string             `json:"lokasi"`
	Lat                 float64            `json:"lat"`
	Lng                 float64            `json:"lng"`
	DistanceKM          float64            `json:"distance_km"`
	BasePrice           float64            `json:"base_price"`
	MedicalSurcharge    float64            `json:"medical_surcharge"`
	PlatformFee         float64            `json:"platform_fee"`
	TotalBiaya          float64            `json:"total_biaya"`
	NurseShareAmount    float64            `json:"nurse_share_amount"`
	Status              string             `json:"status"`
	ETAMinutes          int                `json:"eta_minutes"`
	CancelReason        string             `json:"cancel_reason,omitempty"`
	CancelledBy         string             `json:"cancelled_by,omitempty"`
	RefundAmount        float64            `json:"refund_amount"`
	NurseCompensation   float64            `json:"nurse_compensation"`
	MedicalAccessRevoked bool              `json:"medical_access_revoked"`
	SpecialCondition    bool               `json:"special_condition"`
	Notes               string             `json:"notes"`
	Payment             *Payment           `json:"payment,omitempty"`
	Rating              *Rating            `json:"rating,omitempty"`
	CreatedAt           string             `json:"created_at"`
	UpdatedAt           string             `json:"updated_at"`
}

type Payment struct {
	PembayaranID   int64   `json:"pembayaran_id"`
	PemesananID    int64   `json:"pemesanan_id"`
	Metode         string  `json:"metode"`
	ExpectedAmount float64 `json:"expected_amount"`
	PaidAmount     float64 `json:"paid_amount"`
	Status         string  `json:"status"`
	PaymentCode    string  `json:"payment_code"`
	PaidAt         string  `json:"paid_at,omitempty"`
	RefundedAt     string  `json:"refunded_at,omitempty"`
	CreatedAt      string  `json:"created_at"`
}

type CareLog struct {
	LogID            int64  `json:"log_id"`
	PemesananID      int64  `json:"pemesanan_id"`
	PerawatID        int64  `json:"perawat_id"`
	NurseName        string `json:"nurse_name,omitempty"`
	BloodPressure    string `json:"blood_pressure"`
	HeartRate        int    `json:"heart_rate"`
	Temperature      string `json:"temperature"`
	OxygenSaturation int    `json:"oxygen_saturation"`
	NutritionIntake  string `json:"nutrition_intake"`
	ActivitySummary  string `json:"activity_summary"`
	ClinicalNotes    string `json:"clinical_notes"`
	ClientLocalID    string `json:"client_local_id,omitempty"`
	RecordedAt       string `json:"recorded_at"`
	CreatedAt        string `json:"created_at"`
}

type EmergencyAlert struct {
	AlertID         int64  `json:"alert_id"`
	PemesananID     int64  `json:"pemesanan_id"`
	BookingCode     string `json:"booking_code,omitempty"`
	PerawatID       int64  `json:"perawat_id"`
	NurseName       string `json:"nurse_name,omitempty"`
	Severity        string `json:"severity"`
	Description     string `json:"description"`
	LocationText    string `json:"location_text"`
	NearestHospital string `json:"nearest_hospital"`
	Status          string `json:"status"`
	CreatedAt       string `json:"created_at"`
	ResolvedAt      string `json:"resolved_at,omitempty"`
}

type ChatMessage struct {
	ChatID       int64  `json:"chat_id"`
	PemesananID  int64  `json:"pemesanan_id"`
	SenderUserID int64  `json:"sender_user_id"`
	SenderName   string `json:"sender_name"`
	SenderRole   string `json:"sender_role"`
	Pesan        string `json:"pesan"`
	Waktu        string `json:"waktu"`
}

type Rating struct {
	RatingID    int64  `json:"rating_id"`
	PemesananID int64  `json:"pemesanan_id"`
	PasienID    int64  `json:"pasien_id"`
	PerawatID   int64  `json:"perawat_id"`
	Nilai       int    `json:"nilai"`
	Komentar    string `json:"komentar"`
	CreatedAt   string `json:"created_at"`
}

type Wallet struct {
	WalletID     int64               `json:"wallet_id"`
	UserID       int64               `json:"user_id"`
	Balance      float64             `json:"balance"`
	UpdatedAt    string              `json:"updated_at"`
	Transactions []WalletTransaction `json:"transactions,omitempty"`
}

type WalletTransaction struct {
	TxID        int64   `json:"tx_id"`
	WalletID    int64   `json:"wallet_id"`
	BookingID   *int64  `json:"booking_id,omitempty"`
	Type        string  `json:"type"`
	Amount      float64 `json:"amount"`
	Description string  `json:"description"`
	CreatedAt   string  `json:"created_at"`
}

type Withdrawal struct {
	WithdrawalID  int64   `json:"withdrawal_id"`
	UserID        int64   `json:"user_id"`
	NurseName     string  `json:"nurse_name,omitempty"`
	Amount        float64 `json:"amount"`
	Method        string  `json:"method"`
	AccountNumber string  `json:"account_number"`
	AccountName   string  `json:"account_name"`
	Status        string  `json:"status"`
	CreatedAt     string  `json:"created_at"`
}

type Article struct {
	ArtikelID   int64            `json:"artikel_id"`
	CreatedBy   int64            `json:"created_by"`
	Judul       string           `json:"judul"`
	Kategori    string           `json:"kategori"`
	Ringkasan   string           `json:"ringkasan"`
	Isi         string           `json:"isi"`
	AuthorName  string           `json:"author_name"`
	LikesCount  int              `json:"likes_count"`
	IsLiked     bool             `json:"is_liked"`
	Comments    []ArticleComment `json:"comments,omitempty"`
	CommentCnt  int              `json:"comment_count"`
	Tanggal     string           `json:"tanggal"`
}

type ArticleComment struct {
	CommentID int64  `json:"comment_id"`
	ArtikelID int64  `json:"artikel_id"`
	UserID    int64  `json:"user_id"`
	UserName  string `json:"user_name"`
	UserRole  string `json:"user_role"`
	Isi       string `json:"isi"`
	CreatedAt string `json:"created_at"`
}

type Notification struct {
	NotificationID int64  `json:"notification_id"`
	UserID         int64  `json:"user_id"`
	Title          string `json:"title"`
	Body           string `json:"body"`
	Type           string `json:"type"`
	ReferenceID    int64  `json:"reference_id"`
	IsRead         bool   `json:"is_read"`
	CreatedAt      string `json:"created_at"`
}

type SupportTicket struct {
	TicketID   int64  `json:"ticket_id"`
	UserID     int64  `json:"user_id"`
	UserName   string `json:"user_name,omitempty"`
	UserRole   string `json:"user_role,omitempty"`
	Category   string `json:"category"`
	Subject    string `json:"subject"`
	Message    string `json:"message"`
	Status     string `json:"status"`
	AdminReply string `json:"admin_reply"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type CompanyProfile struct {
	ID                             int64   `json:"id"`
	Name                           string  `json:"name"`
	Tagline                        string  `json:"tagline"`
	Address                        string  `json:"address"`
	Phone                          string  `json:"phone"`
	Email                          string  `json:"email"`
	EmergencyHotline               string  `json:"emergency_hotline"`
	CancellationFeeBeforeDispatch  float64 `json:"cancellation_fee_before_dispatch_pct"`
	CancellationFeeOnTheWay        float64 `json:"cancellation_fee_on_the_way_pct"`
	NurseSharePct                  float64 `json:"nurse_share_pct"`
	MaxRadiusKM                    float64 `json:"max_radius_km"`
	InactivityDays                 int     `json:"inactivity_days"`
}

type AuditLog struct {
	ID          int64  `json:"id"`
	ActorUserID int64  `json:"actor_user_id"`
	ActorName   string `json:"actor_name,omitempty"`
	EntityType  string `json:"entity_type"`
	EntityID    string `json:"entity_id"`
	Action      string `json:"action"`
	OldValue    string `json:"old_value"`
	NewValue    string `json:"new_value"`
	CreatedAt   string `json:"created_at"`
}

type AuthLog struct {
	ID        int64  `json:"id"`
	UserID    *int64 `json:"user_id,omitempty"`
	Email     string `json:"email"`
	Event     string `json:"event"`
	Success   bool   `json:"success"`
	Detail    string `json:"detail"`
	CreatedAt string `json:"created_at"`
}

func NowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}
