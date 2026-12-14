package tests

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kindmatecare/backend/internal/config"
	"kindmatecare/backend/internal/db"
	"kindmatecare/backend/internal/handlers"
	"kindmatecare/backend/internal/realtime"
)

type apiResp struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

func setupTestServer(t *testing.T) (*httptest.Server, *sql.DB) {
	t.Helper()
	cfg := config.Load()
	cfg.DatabasePath = ":memory:"
	cfg.UploadDir = t.TempDir()

	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Seed(database, cfg.PHIEncryptionKey); err != nil {
		t.Fatalf("seed db: %v", err)
	}
	hub := realtime.NewHub()
	srv := handlers.NewServer(database, cfg, hub)
	ts := httptest.NewServer(srv.Router())
	t.Cleanup(func() {
		ts.Close()
		_ = database.Close()
	})
	return ts, database
}

func doReq(t *testing.T, ts *httptest.Server, method, path, token string, body any) (int, apiResp) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req, err := http.NewRequest(method, ts.URL+path, &buf)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do req %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	var parsed apiResp
	_ = json.NewDecoder(resp.Body).Decode(&parsed)
	return resp.StatusCode, parsed
}

func loginAs(t *testing.T, ts *httptest.Server, email, password string) (string, map[string]any) {
	t.Helper()
	code, resp := doReq(t, ts, "POST", "/api/v1/auth/login", "", map[string]string{
		"email":    email,
		"password": password,
	})
	if code != http.StatusOK || !resp.Success {
		t.Fatalf("login failed for %s: status=%d err=%s", email, code, resp.Error)
	}
	var data map[string]any
	_ = json.Unmarshal(resp.Data, &data)
	token, _ := data["token"].(string)
	user, _ := data["user"].(map[string]any)
	return token, user
}

func TestSRSFullLifecycle(t *testing.T) {
	ts, database := setupTestServer(t)

	// 1. Login seeded patient & nurse & admin
	patientToken, _ := loginAs(t, ts, "sari.wijaya@kmc.id", "KmcPass123!")
	nurseToken, _ := loginAs(t, ts, "ners.ratna@kmc.id", "KmcPass123!")
	adminToken, _ := loginAs(t, ts, "admin@kmc.id", "KmcPass123!")

	// 2. FR-25: Non-patient cannot create booking
	code, _ := doReq(t, ts, "POST", "/api/v1/bookings", nurseToken, map[string]any{
		"package_id":         1,
		"duration_type":      "hourly",
		"duration_value":     3,
		"scheduled_start_at": time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
		"lokasi":             "Jakarta",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for nurse creating booking, got %d", code)
	}

	// 3. UU PDP AES-256 Encryption check on medical records
	var rawEnc string
	if err := database.QueryRow(`SELECT encrypted_medical_data FROM patient_medical_records LIMIT 1`).Scan(&rawEnc); err != nil {
		t.Fatalf("query med record: %v", err)
	}
	if len(rawEnc) < 8 || rawEnc[:7] != "enc:v1:" {
		t.Fatalf("expected encrypted payload prefix enc:v1:, got %q", rawEnc)
	}

	// 4. 50KM Radius constraint check (Bandung ~120km from Jakarta Selatan)
	code, resp := doReq(t, ts, "POST", "/api/v1/bookings", patientToken, map[string]any{
		"package_id":         1,
		"perawat_id":         1,
		"medical_record_id":  1,
		"duration_type":      "hourly",
		"duration_value":     3,
		"scheduled_start_at": time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339),
		"lokasi":             "Jl. Dago No. 1, Bandung",
		"lat":                -6.9175,
		"lng":                107.6191,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >50KM distance, got %d (%s)", code, resp.Error)
	}

	// 5. Smart Booking within radius
	startAt := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
	code, resp = doReq(t, ts, "POST", "/api/v1/bookings", patientToken, map[string]any{
		"package_id":         1,
		"perawat_id":         1,
		"medical_record_id":  1,
		"duration_type":      "hourly",
		"duration_value":     4,
		"scheduled_start_at": startAt,
		"lokasi":             "Jl. Kemang Selatan No. 9, Jakarta Selatan",
		"lat":                -6.2650,
		"lng":                106.8140,
		"special_condition":  true,
		"notes":              "Mohon cek tekanan darah sebelum makan siang.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create booking failed: %d %s", code, resp.Error)
	}
	var createdBooking map[string]any
	_ = json.Unmarshal(resp.Data, &createdBooking)
	bookingID := int64(createdBooking["pemesanan_id"].(float64))
	totalBiaya := createdBooking["total_biaya"].(float64)

	// 6. Nurse accepts booking (FR-59)
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/respond", bookingID), nurseToken, map[string]string{
		"action": "accept",
	})
	if code != http.StatusOK {
		t.Fatalf("nurse accept failed: %d", code)
	}

	// 7. FR-53: Payment rejects wrong amount
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/pay", bookingID), patientToken, map[string]any{
		"metode":      "qris",
		"paid_amount": totalBiaya - 10000,
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on payment mismatch, got %d", code)
	}

	// 8. FR-51 & FR-54: Payment succeeds with exact amount
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/pay", bookingID), patientToken, map[string]any{
		"metode":      "va_bca",
		"paid_amount": totalBiaya,
	})
	if code != http.StatusOK {
		t.Fatalf("exact payment failed: %d", code)
	}

	// 9. Nurse status transitions: on_the_way -> in_progress
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/status", bookingID), nurseToken, map[string]any{
		"status":      "on_the_way",
		"eta_minutes": 18,
	})
	if code != http.StatusOK {
		t.Fatalf("on_the_way failed: %d", code)
	}
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/status", bookingID), nurseToken, map[string]any{
		"status": "in_progress",
	})
	if code != http.StatusOK {
		t.Fatalf("in_progress failed: %d", code)
	}

	// 10. Realtime chat + Care logbook + Offline idempotency
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/messages", bookingID), patientToken, map[string]string{
		"pesan": "Pagar rumah sudah dibuka ya Sus.",
	})
	if code != http.StatusCreated {
		t.Fatalf("send chat failed: %d", code)
	}

	logPayload := map[string]any{
		"blood_pressure":    "125/80",
		"heart_rate":        74,
		"temperature":       "36.5",
		"oxygen_saturation": 99,
		"nutrition_intake":  "Makan siang habis",
		"activity_summary":  "Jalan santai 10 menit",
		"clinical_notes":    "Stabil",
		"client_local_id":   "offline-log-uuid-001",
	}
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/logs", bookingID), nurseToken, logPayload)
	if code != http.StatusCreated {
		t.Fatalf("create care log failed: %d", code)
	}
	// Idempotent duplicate sync check
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/logs", bookingID), nurseToken, logPayload)
	if code != http.StatusOK {
		t.Fatalf("idempotent care log sync expected 200, got %d", code)
	}

	// 11. Complete service -> Nurse wallet credited (FR-58) & PHI access revoked (2.4.3)
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/status", bookingID), nurseToken, map[string]any{
		"status": "completed",
	})
	if code != http.StatusOK {
		t.Fatalf("completed status failed: %d", code)
	}

	// Nurse should no longer receive patient_snapshot after completion (2.4.3)
	code, resp = doReq(t, ts, "GET", fmt.Sprintf("/api/v1/bookings/%d", bookingID), nurseToken, nil)
	if code != http.StatusOK {
		t.Fatalf("get booking failed: %d", code)
	}
	var afterComplete map[string]any
	_ = json.Unmarshal(resp.Data, &afterComplete)
	if afterComplete["patient_snapshot"] != nil {
		t.Fatalf("expected patient_snapshot revoked for nurse after completion")
	}

	// 12. FR-56 & FR-57: Chat blocked and hidden from patient/nurse after completion, yet retained in DB
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/messages", bookingID), patientToken, map[string]string{
		"pesan": "Halo lagi",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 sending message after service end, got %d", code)
	}
	code, resp = doReq(t, ts, "GET", fmt.Sprintf("/api/v1/bookings/%d/messages", bookingID), patientToken, nil)
	if code != http.StatusOK {
		t.Fatalf("get messages failed: %d", code)
	}
	var chatPayload map[string]any
	_ = json.Unmarshal(resp.Data, &chatPayload)
	if msgs := chatPayload["messages"].([]any); len(msgs) != 0 {
		t.Fatalf("expected 0 visible messages after expiry (FR-57), got %d", len(msgs))
	}
	var dbChatCount int
	_ = database.QueryRow(`SELECT COUNT(*) FROM chats WHERE pemesanan_id = ?`, bookingID).Scan(&dbChatCount)
	if dbChatCount != 1 {
		t.Fatalf("expected 1 retained chat row in DB (FR-57), got %d", dbChatCount)
	}

	// 13. Nurse withdrawal guard (> balance rejected, <= balance succeeds) (FR-61)
	code, _ = doReq(t, ts, "POST", "/api/v1/nurse/wallet/withdraw", nurseToken, map[string]any{
		"amount":         99999999,
		"method":         "bank_bca",
		"account_number": "1234567890",
		"account_name":   "Ratna Kusuma",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 when withdrawing more than balance, got %d", code)
	}
	code, _ = doReq(t, ts, "POST", "/api/v1/nurse/wallet/withdraw", nurseToken, map[string]any{
		"amount":         100000,
		"method":         "bank_bca",
		"account_number": "1234567890",
		"account_name":   "Ratna Kusuma",
	})
	if code != http.StatusCreated {
		t.Fatalf("expected 201 for valid withdrawal, got %d", code)
	}

	// 14. HR Verification Center: pending nurse (user_id 4) verified by Admin (FR-15, FR-16)
	code, _ = doReq(t, ts, "POST", "/api/v1/admin/users/4/verify", adminToken, map[string]string{
		"status": "verified",
		"note":   "STR terverifikasi",
	})
	if code != http.StatusOK {
		t.Fatalf("admin verify nurse failed: %d", code)
	}

	// 15. Inactivity & Account Recovery (FR-17, FR-23)
	oldTime := time.Now().UTC().Add(-100 * 24 * time.Hour).Format(time.RFC3339)
	_, _ = database.Exec(`UPDATE users SET last_active_at = ? WHERE email = 'sari.wijaya@kmc.id'`, oldTime)
	code, _ = doReq(t, ts, "POST", "/api/v1/auth/login", "", map[string]string{
		"email":    "sari.wijaya@kmc.id",
		"password": "KmcPass123!",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive account, got %d", code)
	}
	code, _ = doReq(t, ts, "POST", "/api/v1/auth/recover", "", map[string]string{
		"email":    "sari.wijaya@kmc.id",
		"password": "KmcPass123!",
	})
	if code != http.StatusOK {
		t.Fatalf("account recovery failed: %d", code)
	}
}

func TestCancellationArticlesSupportAndAdminBI(t *testing.T) {
	ts, _ := setupTestServer(t)

	patientToken, _ := loginAs(t, ts, "sari.wijaya@kmc.id", "KmcPass123!")
	nurseToken, _ := loginAs(t, ts, "ners.ratna@kmc.id", "KmcPass123!")
	ownerToken, _ := loginAs(t, ts, "owner@kmc.id", "KmcPass123!")

	// 1. Booking -> Accept -> Pay -> Cancel after payment (FR-52 refund 85%)
	code, resp := doReq(t, ts, "POST", "/api/v1/bookings", patientToken, map[string]any{
		"package_id":         2,
		"perawat_id":         1,
		"medical_record_id":  1,
		"duration_type":      "hourly",
		"duration_value":     2,
		"scheduled_start_at": time.Now().UTC().Add(6 * time.Hour).Format(time.RFC3339),
		"lokasi":             "Jakarta Selatan",
		"lat":                -6.2567,
		"lng":                106.8012,
	})
	if code != http.StatusCreated {
		t.Fatalf("create booking failed: %d %s", code, resp.Error)
	}
	var b map[string]any
	_ = json.Unmarshal(resp.Data, &b)
	bid := int64(b["pemesanan_id"].(float64))
	total := b["total_biaya"].(float64)

	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/respond", bid), nurseToken, map[string]string{"action": "accept"})
	if code != http.StatusOK {
		t.Fatalf("accept failed: %d", code)
	}
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/pay", bid), patientToken, map[string]any{
		"metode":      "qris",
		"paid_amount": total,
	})
	if code != http.StatusOK {
		t.Fatalf("pay failed: %d", code)
	}
	code, resp = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/bookings/%d/cancel", bid), patientToken, map[string]string{"reason": "Jadwal keluarga berubah"})
	if code != http.StatusOK {
		t.Fatalf("cancel failed: %d", code)
	}
	var cancelled map[string]any
	_ = json.Unmarshal(resp.Data, &cancelled)
	if cancelled["refund_amount"].(float64) <= 0 {
		t.Fatalf("expected positive refund on paid booking cancel, got %v", cancelled["refund_amount"])
	}

	// 2. Articles create, filter, like, comment (FR-63, FR-66, FR-67)
	code, resp = doReq(t, ts, "POST", "/api/v1/admin/articles", ownerToken, map[string]string{
		"judul":    "Tips Ergonomi Merawat Lansia",
		"kategori": "Geriatri",
		"isi":      "Gunakan teknik angkat yang benar agar terhindar dari cedera punggung.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create article failed: %d", code)
	}
	var art map[string]any
	_ = json.Unmarshal(resp.Data, &art)
	aid := int64(art["artikel_id"].(float64))

	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/articles/%d/like", aid), patientToken, nil)
	if code != http.StatusOK {
		t.Fatalf("like failed: %d", code)
	}
	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/articles/%d/comments", aid), patientToken, map[string]string{"isi": "Sangat bermanfaat!"})
	if code != http.StatusCreated {
		t.Fatalf("comment failed: %d", code)
	}

	// 3. Support ticket + Admin reply + BI Stats (FR-44, FR-73)
	code, resp = doReq(t, ts, "POST", "/api/v1/support/tickets", patientToken, map[string]string{
		"category": "question",
		"subject":  "Konfirmasi Refund",
		"message":  "Kapan dana pembatalan masuk ke rekening?",
	})
	if code != http.StatusCreated {
		t.Fatalf("ticket failed: %d", code)
	}
	var tick map[string]any
	_ = json.Unmarshal(resp.Data, &tick)
	tid := int64(tick["ticket_id"].(float64))

	code, _ = doReq(t, ts, "POST", fmt.Sprintf("/api/v1/admin/support/tickets/%d/reply", tid), ownerToken, map[string]string{
		"status":      "resolved",
		"admin_reply": "Dana diproses dalam 1x24 jam kerja.",
	})
	if code != http.StatusOK {
		t.Fatalf("reply ticket failed: %d", code)
	}

	code, _ = doReq(t, ts, "GET", "/api/v1/admin/stats", ownerToken, nil)
	if code != http.StatusOK {
		t.Fatalf("admin stats failed: %d", code)
	}
}
