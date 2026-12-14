package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
	"kindmatecare/backend/internal/realtime"
)

// isChatExpired checks FR-56 & FR-57: chat closes and messages hide from patient/nurse once scheduled_end_at passes or service ends.
func isChatExpired(b *models.Booking) bool {
	if b.Status == models.BookingCompleted || b.Status == models.BookingCancelled || b.Status == models.BookingRejected {
		return true
	}
	if endAt, err := time.Parse(time.RFC3339, b.ScheduledEndAt); err == nil {
		if time.Now().UTC().After(endAt) {
			return true
		}
	}
	return false
}

// GetBookingMessages returns booking chat messages, hiding them from patient/nurse after expiry while retaining DB records (FR-34, FR-37, FR-56, FR-57).
func (s *Server) GetBookingMessages(w http.ResponseWriter, r *http.Request) {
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

	expired := isChatExpired(b)
	// FR-57: Hide messages from patient & nurse once time expires, while keeping rows intact in database
	if expired && (role == models.RolePasien || role == models.RolePerawat) {
		writeJSON(w, http.StatusOK, map[string]any{
			"chat_expired": true,
			"can_send":     false,
			"notice":       "Waktu layanan telah berakhir. Pesan telah dihapus dari percakapan demi menjaga privasi.",
			"messages":     []models.ChatMessage{},
		})
		return
	}

	rows, err := s.DB.Query(`
		SELECT c.chat_id, c.pemesanan_id, c.sender_user_id, u.nama, u.role, c.pesan, c.waktu
		FROM chats c
		JOIN users u ON u.user_id = c.sender_user_id
		WHERE c.pemesanan_id = ?
		ORDER BY c.chat_id ASC`, bookingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat percakapan.")
		return
	}
	defer rows.Close()

	msgs := []models.ChatMessage{}
	for rows.Next() {
		var m models.ChatMessage
		if rows.Scan(&m.ChatID, &m.PemesananID, &m.SenderUserID, &m.SenderName, &m.SenderRole, &m.Pesan, &m.Waktu) == nil {
			msgs = append(msgs, m)
		}
	}

	canSend := !expired && (role == models.RolePasien || role == models.RolePerawat)
	writeJSON(w, http.StatusOK, map[string]any{
		"chat_expired": expired,
		"can_send":     canSend,
		"messages":     msgs,
	})
}

// SendBookingMessage persists and broadcasts a realtime chat message unless service time expired (FR-28, FR-55, FR-56).
func (s *Server) SendBookingMessage(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)
	bookingID, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Pesan string `json:"pesan"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Pesan) == "" {
		writeError(w, http.StatusBadRequest, "Pesan tidak boleh kosong.")
		return
	}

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

	// FR-56: Disallow sending messages past scheduled_end_at or after service completion
	if isChatExpired(b) {
		writeError(w, http.StatusForbidden, "Sesi layanan telah melewati batas waktu. Anda tidak dapat mengirim pesan lagi.")
		return
	}

	now := models.NowRFC3339()
	res, err := s.DB.Exec(`INSERT INTO chats (pemesanan_id, sender_user_id, pesan, waktu) VALUES (?, ?, ?, ?)`,
		bookingID, uid, strings.TrimSpace(req.Pesan), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengirim pesan.")
		return
	}
	chatID, _ := res.LastInsertId()

	var senderName string
	_ = s.DB.QueryRow(`SELECT nama FROM users WHERE user_id = ?`, uid).Scan(&senderName)

	msg := models.ChatMessage{
		ChatID:       chatID,
		PemesananID:  bookingID,
		SenderUserID: uid,
		SenderName:   senderName,
		SenderRole:   role,
		Pesan:        strings.TrimSpace(req.Pesan),
		Waktu:        now,
	}

	// Realtime delivery + notification (FR-28)
	targets := []int64{b.PasienUserID}
	var recipientUID int64
	if b.PerawatUserID != nil {
		targets = append(targets, *b.PerawatUserID)
		if uid == b.PasienUserID {
			recipientUID = *b.PerawatUserID
		} else {
			recipientUID = b.PasienUserID
		}
	}
	s.Hub.SendToUsers(targets, realtime.Event{
		Type:      "chat_message",
		BookingID: bookingID,
		Payload:   msg,
	})
	if recipientUID > 0 {
		s.notifyUser(recipientUID, fmt.Sprintf("Pesan dari %s", senderName), msg.Pesan, "chat", bookingID)
	}

	writeJSON(w, http.StatusCreated, msg)
}
