package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"kindmatecare/backend/internal/middleware"
	"kindmatecare/backend/internal/models"
)

// ListArticles returns health articles supporting search, category filter, sorting, and limit (FR-26, FR-27, FR-67).
func (s *Server) ListArticles(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	sortBy := r.URL.Query().Get("sort") // newest | popular
	limitStr := r.URL.Query().Get("limit")

	query := `
		SELECT a.artikel_id, a.created_by, a.judul, a.kategori, a.ringkasan, a.isi, a.author_name, a.likes_count, a.tanggal,
		       (SELECT COUNT(*) FROM article_comments c WHERE c.artikel_id = a.artikel_id) AS comment_cnt,
		       EXISTS(SELECT 1 FROM article_likes l WHERE l.artikel_id = a.artikel_id AND l.user_id = ?) AS is_liked
		FROM articles a WHERE 1=1`
	args := []any{uid}

	if q != "" {
		like := "%" + q + "%"
		query += ` AND (a.judul LIKE ? OR a.ringkasan LIKE ? OR a.isi LIKE ?)`
		args = append(args, like, like, like)
	}
	if category != "" && strings.ToLower(category) != "semua" {
		query += ` AND LOWER(a.kategori) = LOWER(?)`
		args = append(args, category)
	}

	if sortBy == "popular" {
		query += ` ORDER BY a.likes_count DESC, a.artikel_id DESC`
	} else {
		query += ` ORDER BY a.tanggal DESC, a.artikel_id DESC`
	}

	if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat artikel kesehatan.")
		return
	}
	defer rows.Close()

	list := []models.Article{}
	for rows.Next() {
		var a models.Article
		var likedInt int
		if rows.Scan(&a.ArtikelID, &a.CreatedBy, &a.Judul, &a.Kategori, &a.Ringkasan, &a.Isi, &a.AuthorName, &a.LikesCount, &a.Tanggal, &a.CommentCnt, &likedInt) == nil {
			a.IsLiked = likedInt == 1
			list = append(list, a)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// GetArticle returns full article content and its comments (FR-66).
func (s *Server) GetArticle(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	aid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var a models.Article
	var likedInt int
	err := s.DB.QueryRow(`
		SELECT a.artikel_id, a.created_by, a.judul, a.kategori, a.ringkasan, a.isi, a.author_name, a.likes_count, a.tanggal,
		       EXISTS(SELECT 1 FROM article_likes l WHERE l.artikel_id = a.artikel_id AND l.user_id = ?) AS is_liked
		FROM articles a WHERE a.artikel_id = ?`, uid, aid).
		Scan(&a.ArtikelID, &a.CreatedBy, &a.Judul, &a.Kategori, &a.Ringkasan, &a.Isi, &a.AuthorName, &a.LikesCount, &a.Tanggal, &likedInt)
	if err != nil {
		writeError(w, http.StatusNotFound, "Artikel tidak ditemukan.")
		return
	}
	a.IsLiked = likedInt == 1

	cRows, err := s.DB.Query(`
		SELECT c.comment_id, c.artikel_id, c.user_id, u.nama, u.role, c.isi, c.created_at
		FROM article_comments c JOIN users u ON u.user_id = c.user_id
		WHERE c.artikel_id = ? ORDER BY c.comment_id DESC`, aid)
	if err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var cm models.ArticleComment
			if cRows.Scan(&cm.CommentID, &cm.ArtikelID, &cm.UserID, &cm.UserName, &cm.UserRole, &cm.Isi, &cm.CreatedAt) == nil {
				a.Comments = append(a.Comments, cm)
			}
		}
	}
	a.CommentCnt = len(a.Comments)
	writeJSON(w, http.StatusOK, a)
}

// ToggleArticleLike likes or unlikes an article (FR-66).
func (s *Server) ToggleArticleLike(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	aid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var exists int
	if s.DB.QueryRow(`SELECT COUNT(*) FROM articles WHERE artikel_id = ?`, aid).Scan(&exists) != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "Artikel tidak ditemukan.")
		return
	}

	var liked int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM article_likes WHERE artikel_id = ? AND user_id = ?`, aid, uid).Scan(&liked)
	if liked > 0 {
		_, _ = s.DB.Exec(`DELETE FROM article_likes WHERE artikel_id = ? AND user_id = ?`, aid, uid)
		_, _ = s.DB.Exec(`UPDATE articles SET likes_count = MAX(0, likes_count - 1) WHERE artikel_id = ?`, aid)
	} else {
		_, _ = s.DB.Exec(`INSERT INTO article_likes (artikel_id, user_id) VALUES (?, ?)`, aid, uid)
		_, _ = s.DB.Exec(`UPDATE articles SET likes_count = likes_count + 1 WHERE artikel_id = ?`, aid)
	}

	var newCount int
	_ = s.DB.QueryRow(`SELECT likes_count FROM articles WHERE artikel_id = ?`, aid).Scan(&newCount)
	writeJSON(w, http.StatusOK, map[string]any{
		"artikel_id":  aid,
		"is_liked":    liked == 0,
		"likes_count": newCount,
	})
}

// AddArticleComment adds a user comment on an article (FR-66).
func (s *Server) AddArticleComment(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	aid, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	var req struct {
		Isi string `json:"isi"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Isi) == "" {
		writeError(w, http.StatusBadRequest, "Komentar tidak boleh kosong.")
		return
	}

	now := models.NowRFC3339()
	res, err := s.DB.Exec(`INSERT INTO article_comments (artikel_id, user_id, isi, created_at) VALUES (?, ?, ?, ?)`,
		aid, uid, strings.TrimSpace(req.Isi), now)
	if err != nil {
		writeError(w, http.StatusNotFound, "Artikel tidak ditemukan.")
		return
	}
	cid, _ := res.LastInsertId()

	var userName, userRole string
	_ = s.DB.QueryRow(`SELECT nama, role FROM users WHERE user_id = ?`, uid).Scan(&userName, &userRole)
	writeJSON(w, http.StatusCreated, models.ArticleComment{
		CommentID: cid,
		ArtikelID: aid,
		UserID:    uid,
		UserName:  userName,
		UserRole:  userRole,
		Isi:       strings.TrimSpace(req.Isi),
		CreatedAt: now,
	})
}

// ListNotifications returns user notifications including upcoming schedule reminders (FR-70, FR-71, FR-80).
func (s *Server) ListNotifications(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	rows, err := s.DB.Query(`
		SELECT notification_id, user_id, title, body, type, reference_id, is_read, created_at
		FROM notifications WHERE user_id = ? ORDER BY notification_id DESC LIMIT 50`, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat notifikasi.")
		return
	}
	defer rows.Close()

	list := []models.Notification{}
	for rows.Next() {
		var n models.Notification
		var readInt int
		if rows.Scan(&n.NotificationID, &n.UserID, &n.Title, &n.Body, &n.Type, &n.ReferenceID, &readInt, &n.CreatedAt) == nil {
			n.IsRead = readInt == 1
			list = append(list, n)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// MarkNotificationsRead marks one or all notifications as read.
func (s *Server) MarkNotificationsRead(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	idParam := chi.URLParam(r, "id")
	if idParam == "all" {
		_, _ = s.DB.Exec(`UPDATE notifications SET is_read = 1 WHERE user_id = ?`, uid)
	} else {
		nid, _ := strconv.ParseInt(idParam, 10, 64)
		_, _ = s.DB.Exec(`UPDATE notifications SET is_read = 1 WHERE notification_id = ? AND user_id = ?`, nid, uid)
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Notifikasi diperbarui."})
}

// GetHelpCenter returns structured help guides & FAQ (FR-72).
func (s *Server) GetHelpCenter(w http.ResponseWriter, r *http.Request) {
	policy := s.getCompanyPolicy()
	writeJSON(w, http.StatusOK, map[string]any{
		"company": policy,
		"faqs": []map[string]string{
			{
				"q": "Bagaimana proses verifikasi perawat di Kind Mate Care?",
				"a": "Seluruh perawat dan bidan wajib melampirkan STR dan SIPP aktif serta ijazah. Tim Admin HR memverifikasi keaslian dokumen secara manual sebelum mitra dapat menerima pesanan.",
			},
			{
				"q": "Bagaimana sistem pembatalan dan pengembalian dana bekerja?",
				"a": "Pembatalan sebelum pembayaran tidak dikenakan biaya. Pembatalan setelah pembayaran dikenakan biaya administrasi 15%, dan 50% apabila perawat sudah dalam perjalanan menuju lokasi.",
			},
			{
				"q": "Mengapa chat otomatis tertutup setelah layanan selesai?",
				"a": "Sesuai kebijakan privasi dan UU PDP, akses percakapan dan rekam medis pasien dibatasi hanya selama periode layanan berlangsung untuk melindungi kerahasiaan data keluarga.",
			},
			{
				"q": "Berapa jangkauan area layanan Kind Mate Care?",
				"a": "Layanan fase awal mencakup radius maksimal 50 KM dari titik keberangkatan perawat untuk menjamin ketepatan waktu kedatangan.",
			},
		},
	})
}

// ListSupportTickets returns tickets for the current user (or all for admin/superadmin) (FR-73).
func (s *Server) ListSupportTickets(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	role := middleware.UserRole(r)

	query := `
		SELECT t.ticket_id, t.user_id, u.nama, u.role, t.category, t.subject, t.message, t.status, t.admin_reply, t.created_at, t.updated_at
		FROM support_tickets t JOIN users u ON u.user_id = t.user_id`
	var args []any
	if role != models.RoleAdmin && role != models.RoleSuperAdmin {
		query += ` WHERE t.user_id = ?`
		args = append(args, uid)
	}
	query += ` ORDER BY t.ticket_id DESC`

	rows, err := s.DB.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal memuat daftar pengaduan.")
		return
	}
	defer rows.Close()

	list := []models.SupportTicket{}
	for rows.Next() {
		var t models.SupportTicket
		if rows.Scan(&t.TicketID, &t.UserID, &t.UserName, &t.UserRole, &t.Category, &t.Subject, &t.Message, &t.Status, &t.AdminReply, &t.CreatedAt, &t.UpdatedAt) == nil {
			list = append(list, t)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// CreateSupportTicket submits a new complaint or question (FR-73).
func (s *Server) CreateSupportTicket(w http.ResponseWriter, r *http.Request) {
	uid := middleware.UserID(r)
	var req struct {
		Category string `json:"category"`
		Subject  string `json:"subject"`
		Message  string `json:"message"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Format pengaduan tidak valid.")
		return
	}
	if strings.TrimSpace(req.Subject) == "" || strings.TrimSpace(req.Message) == "" {
		writeError(w, http.StatusBadRequest, "Subjek dan pesan pengaduan wajib diisi.")
		return
	}
	if req.Category != "complaint" && req.Category != "question" && req.Category != "technical" {
		req.Category = "question"
	}

	now := models.NowRFC3339()
	res, err := s.DB.Exec(`
		INSERT INTO support_tickets (user_id, category, subject, message, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'open', ?, ?)`,
		uid, req.Category, strings.TrimSpace(req.Subject), strings.TrimSpace(req.Message), now, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Gagal mengirim pengaduan.")
		return
	}
	tid, _ := res.LastInsertId()
	s.notifyAdmins("Tiket Pengaduan Baru", req.Subject, "support", tid)

	writeJSON(w, http.StatusCreated, models.SupportTicket{
		TicketID:  tid,
		UserID:    uid,
		Category:  req.Category,
		Subject:   strings.TrimSpace(req.Subject),
		Message:   strings.TrimSpace(req.Message),
		Status:    "open",
		CreatedAt: now,
		UpdatedAt: now,
	})
}
