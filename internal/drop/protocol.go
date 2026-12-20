package drop

import (
	"crypto/rand"
	"encoding/hex"
	"mime"
	"net"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	Version               = "2.2"
	DefaultPort           = 53317
	DefaultMulticastGroup = "224.0.0.167"
	APIPrefix             = "/api/localsend/v2"
)

type Protocol string

const (
	ProtocolHTTP  Protocol = "http"
	ProtocolHTTPS Protocol = "https"
	ProtocolWeb   Protocol = "web" // Connected live browser peer via SSE
)

type DeviceType string

const (
	DeviceMobile   DeviceType = "mobile"
	DeviceDesktop  DeviceType = "desktop"
	DeviceWeb      DeviceType = "web"
	DeviceHeadless DeviceType = "headless"
	DeviceServer   DeviceType = "server"
)

type Device struct {
	Alias       string     `json:"alias"`
	Version     string     `json:"version,omitempty"`
	DeviceModel string     `json:"deviceModel,omitempty"`
	DeviceType  DeviceType `json:"deviceType,omitempty"`
	Fingerprint string     `json:"fingerprint"`
	Port        int        `json:"port,omitempty"`
	Protocol    Protocol   `json:"protocol,omitempty"`
	Download    bool       `json:"download,omitempty"`

	IP       string    `json:"-"`
	LastSeen time.Time `json:"-"`
	WebID    string    `json:"-"`
}

func (d Device) WireResponse() Device {
	d.Port, d.Protocol, d.IP, d.LastSeen, d.WebID = 0, "", "", time.Time{}, ""
	return d
}

func (d Device) Addr() string {
	port := d.Port
	if port == 0 {
		port = DefaultPort
	}
	return net.JoinHostPort(d.IP, strconv.Itoa(port))
}

func (d Device) URLBase() string {
	scheme := string(d.Protocol)
	if scheme == "" || scheme == string(ProtocolWeb) {
		scheme = string(ProtocolHTTP)
	}
	return scheme + "://" + d.Addr()
}

type Metadata struct {
	Modified string `json:"modified,omitempty"`
	Accessed string `json:"accessed,omitempty"`
}

type File struct {
	ID       string    `json:"id"`
	FileName string    `json:"fileName"`
	Size     int64     `json:"size"`
	FileType string    `json:"fileType"`
	SHA256   string    `json:"sha256,omitempty"`
	Preview  string    `json:"preview,omitempty"`
	Metadata *Metadata `json:"metadata,omitempty"`
}

func (f File) IsInlineText() bool {
	return strings.HasPrefix(strings.ToLower(f.FileType), "text/plain") && strings.TrimSpace(f.Preview) != ""
}

type PrepareUploadRequest struct {
	Info  Device          `json:"info"`
	Files map[string]File `json:"files"`
}

type PrepareUploadResponse struct {
	SessionID string            `json:"sessionId"`
	Files     map[string]string `json:"files"`
}

func SortedFiles(files map[string]File) []File {
	out := make([]File, 0, len(files))
	for _, f := range files {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FileName != out[j].FileName {
			return out[i].FileName < out[j].FileName
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func TotalSize(files []File) int64 {
	var total int64
	for _, f := range files {
		total += f.Size
	}
	return total
}

func NewID(nBytes int) string {
	if nBytes <= 0 {
		nBytes = 16
	}
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func MIMEForName(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t := mime.TypeByExtension(ext); t != "" {
		if i := strings.IndexByte(t, ';'); i >= 0 {
			t = strings.TrimSpace(t[:i])
		}
		return t
	}
	switch ext {
	case ".md":
		return "text/markdown"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".toml":
		return "text/toml"
	case ".apk":
		return "application/vnd.android.package-archive"
	case ".heic":
		return "image/heic"
	}
	return "application/octet-stream"
}
