package config

import (
	"crypto/sha256"
	"os"
)

// Config holds runtime configuration for the Kind Mate Care backend server.
type Config struct {
	Port            string
	DatabasePath    string
	UploadDir       string
	JWTSecret       []byte
	PHIEncryptionKey []byte
	GoogleClientID  string
	InactivityDays  int
}

// Load builds Config from environment variables with sensible local defaults.
func Load() Config {
	port := getEnv("PORT", "8080")
	dbPath := getEnv("DATABASE_PATH", "./data/kmc.db")
	uploadDir := getEnv("UPLOAD_DIR", "./uploads")
	jwtSecret := getEnv("JWT_SECRET", "kmc-dev-jwt-secret-change-in-production-2026")
	phiSecret := getEnv("PHI_ENCRYPTION_SECRET", "kmc-uu-pdp-27-2022-aes-256-key-2026")
	googleClientID := getEnv("GOOGLE_CLIENT_ID", "")

	// Derive exact 32-byte key for AES-256-GCM encryption of PHI/PII data (UU PDP No. 27/2022).
	keyHash := sha256.Sum256([]byte(phiSecret))

	return Config{
		Port:             port,
		DatabasePath:     dbPath,
		UploadDir:        uploadDir,
		JWTSecret:        []byte(jwtSecret),
		PHIEncryptionKey: keyHash[:],
		GoogleClientID:   googleClientID,
		InactivityDays:   90,
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
