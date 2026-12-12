package config

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"
)

type ConfigFile struct {
	Port         string `json:"port,omitempty"`
	ReadTimeout  string `json:"read_timeout,omitempty"`
	WriteTimeout string `json:"write_timeout,omitempty"`
	IdleTimeout  string `json:"idle_timeout,omitempty"`

	PostgresDSN     string `json:"postgres_dsn,omitempty"`
	PostgresMaxConn *int   `json:"postgres_max_conn,omitempty"`
	PostgresMinConn *int   `json:"postgres_min_conn,omitempty"`

	RedisAddr     string `json:"redis_addr,omitempty"`
	RedisPassword string `json:"redis_password,omitempty"`
	RedisDB       *int   `json:"redis_db,omitempty"`

	JWTSecret     string `json:"jwt_secret,omitempty"`
	JWTExpiration string `json:"jwt_expiration,omitempty"`
	CORSOrigins   string `json:"cors_origins,omitempty"`

	StorageBackend string `json:"storage_backend,omitempty"`
	StorageRoot    string `json:"storage_root,omitempty"`
	S3Endpoint     string `json:"s3_endpoint,omitempty"`
	S3Bucket       string `json:"s3_bucket,omitempty"`
	S3AccessKey    string `json:"s3_access_key,omitempty"`
	S3SecretKey    string `json:"s3_secret_key,omitempty"`

	RateLimitRPM    *int   `json:"rate_limit_rpm,omitempty"`
	RateLimitGlobal *int   `json:"rate_limit_global,omitempty"`
	LogLevel        string `json:"log_level,omitempty"`
}

func configPath() string {
	if p := os.Getenv("CONFIG_FILE"); p != "" {
		return p
	}
	return "config/config.json"
}

func loadConfigFile() {
	path := configPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		found := findFileUpward(path)
		if found != path {
			path = found
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}

	var cf ConfigFile
	if err := json.Unmarshal(stripJSONComments(data), &cf); err != nil {
		_, _ = os.Stderr.WriteString("WARN: config file " + path + " parse error: " + err.Error() + "\n")
		return
	}

	setIfNot("PORT", cf.Port)
	setIfNot("READ_TIMEOUT", cf.ReadTimeout)
	setIfNot("WRITE_TIMEOUT", cf.WriteTimeout)
	setIfNot("IDLE_TIMEOUT", cf.IdleTimeout)
	setIfNot("POSTGRES_DSN", cf.PostgresDSN)
	setIfNotInt("POSTGRES_MAX_CONN", cf.PostgresMaxConn)
	setIfNotInt("POSTGRES_MIN_CONN", cf.PostgresMinConn)
	setIfNot("REDIS_ADDR", cf.RedisAddr)
	setIfNot("REDIS_PASSWORD", cf.RedisPassword)
	setIfNotInt("REDIS_DB", cf.RedisDB)
	setIfNot("JWT_SECRET", cf.JWTSecret)
	setIfNot("JWT_EXPIRATION", cf.JWTExpiration)
	setIfNot("CORS_ORIGINS", cf.CORSOrigins)
	setIfNot("STORAGE_BACKEND", cf.StorageBackend)
	setIfNot("STORAGE_ROOT", cf.StorageRoot)
	setIfNot("S3_ENDPOINT", cf.S3Endpoint)
	setIfNot("S3_BUCKET", cf.S3Bucket)
	setIfNot("S3_ACCESS_KEY", cf.S3AccessKey)
	setIfNot("S3_SECRET_KEY", cf.S3SecretKey)
	setIfNotInt("RATE_LIMIT_RPM", cf.RateLimitRPM)
	setIfNotInt("RATE_LIMIT_GLOBAL", cf.RateLimitGlobal)
	setIfNot("LOG_LEVEL", cf.LogLevel)
}

func setIfNot(key, val string) {
	if val == "" {
		return
	}
	if os.Getenv(key) == "" {
		_ = os.Setenv(key, val)
	}
}

func setIfNotInt(key string, val *int) {
	if val == nil {
		return
	}
	if os.Getenv(key) == "" {
		_ = os.Setenv(key, strconv.Itoa(*val))
	}
}

func stripJSONComments(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	out := make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		c := data[i]

		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}

		switch {
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			i += 2
			for i+1 < len(data) && (data[i] != '*' || data[i+1] != '/') {
				i++
			}
			i++
			out = append(out, ' ')
		default:
			out = append(out, c)
		}
	}
	return out
}
