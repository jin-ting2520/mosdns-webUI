// Package config loads the controller configuration before any listener starts.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server struct {
		PublicListen   string   `yaml:"public_listen"`
		InternalListen string   `yaml:"internal_listen"`
		TrustedProxies []string `yaml:"trusted_proxies"`
		// TrustedProxyPrefixes 由 TrustedProxies 解析得到，运行时用于解析 X-Forwarded-For。
		TrustedProxyPrefixes []netip.Prefix `yaml:"-"`
	} `yaml:"server"`
	Storage struct {
		Path string `yaml:"path"`
	} `yaml:"storage"`
	Mosdns struct {
		BaseURL   string `yaml:"base_url"`
		TokenFile string `yaml:"token_file"`
	} `yaml:"mosdns"`
	Web struct {
		// BasePath 是 WebUI 与 API 的反向代理挂载前缀（如 /mosdns），默认根路径。
		// 前端资源使用相对路径，controller 在 index.html 注入 <base> 并剥离该前缀。
		BasePath      string        `yaml:"base_path"`
		SecureCookie  bool          `yaml:"secure_cookie"`
		SessionTTL    time.Duration `yaml:"-"`
		SessionTTLRaw string        `yaml:"session_ttl"`
	} `yaml:"web"`
	HTTP struct {
		MaxBodyBytes int64         `yaml:"max_body_bytes"`
		Timeout      time.Duration `yaml:"-"`
		TimeoutRaw   string        `yaml:"timeout"`
	} `yaml:"http"`
	Rules struct {
		// SubscriptionAllowPrivate 允许订阅 URL 解析到 RFC1918/回环地址。
		// 默认 false：防止管理员可控 URL 把 controller 变成内网探测/云元数据访问跳板。
		SubscriptionAllowPrivate bool `yaml:"subscription_allow_private"`
	} `yaml:"rules"`
}

func Default() Config {
	var c Config
	c.Server.PublicListen, c.Server.InternalListen = "0.0.0.0:8080", "0.0.0.0:8081"
	c.Storage.Path = "/var/lib/mosdns-controller/controller.db"
	c.Mosdns.BaseURL, c.Mosdns.TokenFile = "http://mosdns:9091", "/run/secrets/mosdns_control_token"
	c.Web.SessionTTLRaw, c.HTTP.MaxBodyBytes, c.HTTP.TimeoutRaw = "24h", 64<<20, "30s"
	return c
}

// Load uses a strict YAML decoder so misspelled security options cannot be ignored.
func Load(path string) (Config, error) {
	c := Default()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		decoder := yaml.NewDecoder(strings.NewReader(string(data)))
		decoder.KnownFields(true)
		if err := decoder.Decode(&c); err != nil {
			return Config{}, fmt.Errorf("decode config: %w", err)
		}
	}
	if err := applyEnv(&c); err != nil {
		return Config{}, err
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func applyEnv(c *Config) error {
	setString("CONTROLLER_PUBLIC_LISTEN", &c.Server.PublicListen)
	setString("CONTROLLER_INTERNAL_LISTEN", &c.Server.InternalListen)
	setString("CONTROLLER_STORAGE_PATH", &c.Storage.Path)
	setString("CONTROLLER_MOSDNS_BASE_URL", &c.Mosdns.BaseURL)
	setString("CONTROLLER_MOSDNS_TOKEN_FILE", &c.Mosdns.TokenFile)
	setString("CONTROLLER_SESSION_TTL", &c.Web.SessionTTLRaw)
	setString("CONTROLLER_BASE_PATH", &c.Web.BasePath)
	setString("CONTROLLER_HTTP_TIMEOUT", &c.HTTP.TimeoutRaw)
	if err := setBool("CONTROLLER_SECURE_COOKIE", &c.Web.SecureCookie); err != nil {
		return err
	}
	if raw := os.Getenv("CONTROLLER_MAX_BODY_BYTES"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("CONTROLLER_MAX_BODY_BYTES: %w", err)
		}
		c.HTTP.MaxBodyBytes = n
	}
	return nil
}
func setString(name string, target *string) {
	if value := os.Getenv(name); value != "" {
		*target = value
	}
}
func setBool(name string, target *bool) error {
	if value := os.Getenv(name); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		*target = parsed
	}
	return nil
}

func (c *Config) Validate() error {
	for _, address := range []string{c.Server.PublicListen, c.Server.InternalListen} {
		if _, _, err := net.SplitHostPort(address); err != nil {
			return fmt.Errorf("invalid listen address %q: %w", address, err)
		}
	}
	if c.Server.PublicListen == c.Server.InternalListen {
		return errors.New("public and internal listeners must differ")
	}
	if strings.TrimSpace(c.Storage.Path) == "" {
		return errors.New("storage.path is required")
	}
	parsedURL, err := url.ParseRequestURI(c.Mosdns.BaseURL)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return errors.New("mosdns.base_url must be an absolute URL")
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return errors.New("mosdns.base_url must use http or https")
	}
	if err := c.parseTrustedProxies(); err != nil {
		return err
	}
	if c.Web.SessionTTL, err = time.ParseDuration(c.Web.SessionTTLRaw); err != nil || c.Web.SessionTTL <= 0 {
		return errors.New("web.session_ttl must be a positive duration")
	}
	if c.HTTP.Timeout, err = time.ParseDuration(c.HTTP.TimeoutRaw); err != nil || c.HTTP.Timeout <= 0 {
		return errors.New("http.timeout must be a positive duration")
	}
	if c.HTTP.MaxBodyBytes <= 0 || c.HTTP.MaxBodyBytes > 64<<20 {
		return errors.New("http.max_body_bytes must be between 1 and 67108864")
	}
	basePath, err := normalizeBasePath(c.Web.BasePath)
	if err != nil {
		return err
	}
	c.Web.BasePath = basePath
	return nil
}

// normalizeBasePath 接受空字符串或 "/" 表示根路径，或像 /mosdns 这样的单级/多级前缀。
func normalizeBasePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "/")
	if raw == "" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "?#") || path.Clean(raw) != raw || strings.Contains(raw, "//") {
		return "", fmt.Errorf("web.base_path must be empty or a clean absolute path without query, got %q", raw)
	}
	return raw, nil
}

// parseTrustedProxies 把配置中的 CIDR/单 IP 解析为运行期前缀集合。
func (c *Config) parseTrustedProxies() error {
	prefixes := make([]netip.Prefix, 0, len(c.Server.TrustedProxies))
	for _, raw := range c.Server.TrustedProxies {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(value); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		address, err := netip.ParseAddr(value)
		if err != nil {
			return fmt.Errorf("server.trusted_proxies: invalid CIDR or IP %q", raw)
		}
		prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
	}
	c.Server.TrustedProxyPrefixes = prefixes
	return nil
}
