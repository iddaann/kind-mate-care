package handlers

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kindmatecare/backend/internal/config"
	"kindmatecare/backend/internal/models"
	"kindmatecare/backend/internal/realtime"
)

// Server holds shared dependencies across HTTP and WebSocket handlers.
type Server struct {
	DB  *sql.DB
	Cfg config.Config
	Hub *realtime.Hub
}

func NewServer(database *sql.DB, cfg config.Config, hub *realtime.Hub) *Server {
	return &Server{DB: database, Cfg: cfg, Hub: hub}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": status >= 200 && status < 300,
		"data":    data,
	})
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": false,
		"error":   message,
	})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 10<<20)) // 10MB limit
	return dec.Decode(dst)
}

func (s *Server) logAuth(userID *int64, email, event string, success bool, detail string) {
	succInt := 0
	if success {
		succInt = 1
	}
	_, _ = s.DB.Exec(`
		INSERT INTO auth_logs (user_id, email, event, success, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		userID, email, event, succInt, detail, models.NowRFC3339(),
	)
}

func (s *Server) logAudit(actorUserID int64, entityType, entityID, action, oldVal, newVal string) {
	_, _ = s.DB.Exec(`
		INSERT INTO audit_logs (actor_user_id, entity_type, entity_id, action, old_value, new_value, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		actorUserID, entityType, entityID, action, oldVal, newVal, models.NowRFC3339(),
	)
}

func (s *Server) notifyUser(userID int64, title, body, nType string, refID int64) {
	now := models.NowRFC3339()
	res, err := s.DB.Exec(`
		INSERT INTO notifications (user_id, title, body, type, reference_id, is_read, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)`,
		userID, title, body, nType, refID, now,
	)
	if err == nil {
		nid, _ := res.LastInsertId()
		s.Hub.SendToUsers([]int64{userID}, realtime.Event{
			Type:      "notification",
			UserID:    userID,
			BookingID: refID,
			Payload: models.Notification{
				NotificationID: nid,
				UserID:         userID,
				Title:          title,
				Body:           body,
				Type:           nType,
				ReferenceID:    refID,
				IsRead:         false,
				CreatedAt:      now,
			},
		})
	}
}

func (s *Server) notifyAdmins(title, body, nType string, refID int64) {
	rows, err := s.DB.Query(`SELECT user_id FROM users WHERE role IN ('admin','superadmin') AND status_akun = 'active'`)
	if err != nil {
		return
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var uid int64
		if rows.Scan(&uid) == nil {
			ids = append(ids, uid)
		}
	}
	for _, uid := range ids {
		s.notifyUser(uid, title, body, nType, refID)
	}
}

// haversineKM calculates distance in kilometers between two lat/lng coordinates.
func haversineKM(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusKM = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180.0
	dLng := (lng2 - lng1) * math.Pi / 180.0
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*math.Pi/180.0)*math.Cos(lat2*math.Pi/180.0)*
			math.Sin(dLng/2)*math.Sin(dLng/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return math.Round(earthRadiusKM*c*10) / 10
}

// saveBase64Upload decodes an optional data-URI / base64 image or returns an existing path/URL safely.
func (s *Server) saveBase64Upload(prefix, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.HasPrefix(raw, "/uploads/") || strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw, nil
	}
	ext := ".png"
	b64 := raw
	if strings.HasPrefix(raw, "data:") {
		parts := strings.SplitN(raw, ",", 2)
		if len(parts) == 2 {
			if strings.Contains(parts[0], "jpeg") || strings.Contains(parts[0], "jpg") {
				ext = ".jpg"
			} else if strings.Contains(parts[0], "pdf") {
				ext = ".pdf"
			}
			b64 = parts[1]
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		// Treat short textual/placeholder reference paths safely without failing upload
		if len(raw) < 255 && !strings.Contains(raw, "..") {
			return raw, nil
		}
		return "", fmt.Errorf("invalid base64 file data")
	}
	if err := os.MkdirAll(s.Cfg.UploadDir, 0o755); err != nil {
		return "", err
	}
	filename := fmt.Sprintf("%s-%d%s", prefix, time.Now().UnixNano(), ext)
	fullPath := filepath.Join(s.Cfg.UploadDir, filename)
	if err := os.WriteFile(fullPath, decoded, 0o644); err != nil {
		return "", err
	}
	return "/uploads/" + filename, nil
}

func (s *Server) getCompanyPolicy() models.CompanyProfile {
	var cp models.CompanyProfile
	err := s.DB.QueryRow(`
		SELECT id, name, tagline, address, phone, email, emergency_hotline,
		       cancellation_fee_before_dispatch_pct, cancellation_fee_on_the_way_pct,
		       nurse_share_pct, max_radius_km, inactivity_days
		FROM company_profile WHERE id = 1`).
		Scan(&cp.ID, &cp.Name, &cp.Tagline, &cp.Address, &cp.Phone, &cp.Email, &cp.EmergencyHotline,
			&cp.CancellationFeeBeforeDispatch, &cp.CancellationFeeOnTheWay,
			&cp.NurseSharePct, &cp.MaxRadiusKM, &cp.InactivityDays)
	if err != nil {
		return models.CompanyProfile{
			ID:                            1,
			Name:                          "Kind Mate Care Solutions",
			CancellationFeeBeforeDispatch: 15,
			CancellationFeeOnTheWay:       50,
			NurseSharePct:                 80,
			MaxRadiusKM:                   50,
			InactivityDays:                90,
		}
	}
	return cp
}
