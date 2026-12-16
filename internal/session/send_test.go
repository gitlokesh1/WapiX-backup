package session

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCheckPublicHostRejectsPrivate(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/photo.jpg",
		"http://10.0.0.5/photo.jpg",
		"http://192.168.1.1/photo.jpg",
		"http://[::1]/photo.jpg",
		"http://169.254.169.254/latest/meta-data",
		"ftp://example.com/photo.jpg",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url parse %q: %v", raw, err)
		}
		if err := checkPublicHost(context.Background(), u); err == nil {
			t.Errorf("checkPublicHost(%q) ne mana nahi kiya", raw)
		}
	}
	// Public IP seedha diya ho to chalega (DNS ki zaroorat nahi).
	u, _ := url.Parse("https://8.8.8.8/photo.jpg")
	if err := checkPublicHost(context.Background(), u); err != nil {
		t.Errorf("checkPublicHost(public IP) fail: %v", err)
	}
}

// Pinned dial: DNS jaancha hua public IP hi dial hona chahiye, hostname
// dobara resolve nahi hona chahiye (rebinding band).
func TestDownloadMediaPinnedDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("photo-data"))
	}))
	defer srv.Close()
	srvAddr := strings.TrimPrefix(srv.URL, "http://")
	_, srvPort, _ := net.SplitHostPort(srvAddr)

	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		if host != "media.example.test" {
			t.Errorf("lookup host %q, media.example.test chahiye tha", host)
		}
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	var dialedAddr string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialedAddr = addr
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	}
	client := newMediaClient(lookup, dial, nil)
	data, mime, err := downloadMedia(context.Background(),
		"http://media.example.test:"+srvPort+"/photo.jpg", client, lookup)
	if err != nil {
		t.Fatalf("download fail: %v", err)
	}
	if string(data) != "photo-data" || mime != "image/jpeg" {
		t.Fatalf("data/mime galat: %q %q", data, mime)
	}
	if dialedAddr != "93.184.216.34:"+srvPort {
		t.Fatalf("dial jaanche IP par hona chahiye tha, hua %q", dialedAddr)
	}
}

// DNS ek public aur ek private IP de (rebinding chaal) to download
// mana hona chahiye aur dial bilkul nahi hona chahiye.
func TestDownloadMediaRebindingRejected(t *testing.T) {
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("169.254.169.254")}, nil
	}
	dialed := false
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = true
		return nil, context.Canceled
	}
	client := newMediaClient(lookup, dial, nil)
	if _, _, err := downloadMedia(context.Background(),
		"http://media.example.test/photo.jpg", client, lookup); err == nil {
		t.Fatal("private IP wale DNS jawab par download mana hona chahiye tha")
	}
	if dialed {
		t.Fatal("mana host par dial ho gaya")
	}
}

// TLS me ServerName asal hostname rehna chahiye: certificate
// example.com ke naam ka hai, dial jaanche IP par hota hai, phir bhi
// jaanch pass honi chahiye. Galat hostname par wahi certificate fail
// hona chahiye (IP par jaanch hoti to dono ek jaise hote).
func TestDownloadMediaTLSServerName(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("tls-photo"))
	}))
	defer srv.Close()
	srvAddr := strings.TrimPrefix(srv.URL, "https://")
	_, srvPort, _ := net.SplitHostPort(srvAddr)

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	}
	client := newMediaClient(lookup, dial, tlsCfg)

	data, _, err := downloadMedia(context.Background(),
		"https://example.com:"+srvPort+"/photo.png", client, lookup)
	if err != nil {
		t.Fatalf("sahi hostname par TLS download fail: %v", err)
	}
	if string(data) != "tls-photo" {
		t.Fatalf("data galat: %q", data)
	}
	if _, _, err := downloadMedia(context.Background(),
		"https://galat.example.test:"+srvPort+"/photo.png", client, lookup); err == nil {
		t.Fatal("galat hostname par certificate jaanch fail honi chahiye thi")
	}
}

// Redirect private pate par jaye to mana hona chahiye.
func TestDownloadMediaRedirectToPrivateRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/gupt", http.StatusFound)
	}))
	defer srv.Close()
	srvAddr := strings.TrimPrefix(srv.URL, "http://")
	_, srvPort, _ := net.SplitHostPort(srvAddr)
	lookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srvAddr)
	}
	client := newMediaClient(lookup, dial, nil)
	if _, _, err := downloadMedia(context.Background(),
		"http://media.example.test:"+srvPort+"/photo.jpg", client, lookup); err == nil {
		t.Fatal("private pate par redirect mana hona chahiye tha")
	}
}
