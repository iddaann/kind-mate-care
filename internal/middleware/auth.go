package middleware

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"kindmatecare/backend/internal/models"
)

type ctxKey string

const (
	CtxUserID ctxKey = "user_id"
	CtxRole   ctxKey = "role"
	CtxEmail  ctxKey = "email"
)

type Claims struct {
	UserID int64  `json:"user_id"`
	Role   string `json:"role"`
	Email  string `json:"email"`
	jwt.RegisteredClaims
}

// GenerateToken signs an HS256 JWT token for the given user.
func GenerateToken(secret []byte, userID int64, role, email string) (string, error) {
	claims := Claims{
		UserID: userID,
		Role:   role,
		Email:  email,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(72 * time.Hour)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

// CORS adds permissive development CORS headers for mobile/web clients.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthRequired verifies the JWT bearer token (or query token for WebSocket), checks active status & inactivity (FR-17, FR-20, FR-22).
func AuthRequired(database *sql.DB, secret []byte, inactivityDays int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr := ""
			authHeader := r.Header.Get("Authorization")
			if strings.HasPrefix(authHeader, "Bearer ") {
				tokenStr = strings.TrimPrefix(authHeader, "Bearer ")
			} else if q := r.URL.Query().Get("token"); q != "" {
				tokenStr = q
			}

			if tokenStr == "" {
				writeAuthError(w, http.StatusUnauthorized, "Autentikasi diperlukan. Silakan masuk terlebih dahulu.")
				return
			}

			claims := &Claims{}
			tok, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (interface{}, error) {
				return secret, nil
			})
			if err != nil || !tok.Valid {
				writeAuthError(w, http.StatusUnauthorized, "Sesi tidak valid atau telah kedaluwarsa.")
				return
			}

			var statusAkun, role, email, lastActive string
			err = database.QueryRow(`SELECT status_akun, role, email, last_active_at FROM users WHERE user_id = ?`, claims.UserID).
				Scan(&statusAkun, &role, &email, &lastActive)
			if err == sql.ErrNoRows {
				writeAuthError(w, http.StatusUnauthorized, "Akun pengguna tidak ditemukan.")
				return
			} else if err != nil {
				writeAuthError(w, http.StatusInternalServerError, "Gagal memverifikasi akun.")
				return
			}

			// FR-17: Auto-deactivate accounts inactive past configured threshold
			if statusAkun == models.AccountActive && inactivityDays > 0 {
				if parsed, pErr := time.Parse(time.RFC3339, lastActive); pErr == nil {
					if time.Since(parsed) > time.Duration(inactivityDays)*24*time.Hour {
						_, _ = database.Exec(`UPDATE users SET status_akun = 'inactive', updated_at = ? WHERE user_id = ?`, models.NowRFC3339(), claims.UserID)
						statusAkun = models.AccountInactive
					}
				}
			}

			if statusAkun == models.AccountInactive || statusAkun == models.AccountSuspended {
				writeAuthError(w, http.StatusForbidden, "Akun dinonaktifkan karena tidak aktif atau ditangguhkan. Silakan lakukan pemulihan akun.")
				return
			}

			// Update last_active_at
			_, _ = database.Exec(`UPDATE users SET last_active_at = ? WHERE user_id = ?`, models.NowRFC3339(), claims.UserID)

			ctx := context.WithValue(r.Context(), CtxUserID, claims.UserID)
			ctx = context.WithValue(ctx, CtxRole, role)
			ctx = context.WithValue(ctx, CtxEmail, email)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireRoles enforces Role-Based Access Control (FR-20, FR-25, FR-65).
func RequireRoles(allowed ...string) func(http.Handler) http.Handler {
	allowedSet := make(map[string]bool, len(allowed))
	for _, r := range allowed {
		allowedSet[r] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			role, _ := r.Context().Value(CtxRole).(string)
			// Superadmin can access all features (FR-65) unless explicitly restricted (e.g. patient-only booking endpoint checks explicit role when needed)
			if !allowedSet[role] {
				writeAuthError(w, http.StatusForbidden, "Anda tidak memiliki izin akses untuk fitur ini.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func UserID(r *http.Request) int64 {
	v, _ := r.Context().Value(CtxUserID).(int64)
	return v
}

func UserRole(r *http.Request) string {
	v, _ := r.Context().Value(CtxRole).(string)
	return v
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":   msg,
		"success": false,
	})
}
