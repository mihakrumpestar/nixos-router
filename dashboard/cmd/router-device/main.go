// Command router-device reads one managed device. It runs outside both
// dashboard services; only its structured report crosses that boundary.
package main

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/status"
)

func main() {
	var err error
	if len(os.Args) >= 2 && os.Args[1] == "watch" {
		err = watch(os.Args[2:])
	} else if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		err = run(os.Args[1:], filepath.Join(dir, "login"), os.Stdout)
	} else {
		err = errors.New("missing credentials directory")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Device poll failed")
		os.Exit(1)
	}
}

func run(args []string, path string, out io.Writer) error {
	s, err := newSession(args, path)
	if err != nil {
		return err
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(context.Background(), pollTimeout)
	defer cancel()
	report, err := s.poll(ctx, true)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

// A session belongs to one serial poller. Discard it on any failed poll.
type session struct {
	console        *console
	ip             string
	user, password string
	ap, loggedIn   bool
	last           status.Report
}

func newSession(args []string, path string) (*session, error) {
	if len(args) < 2 {
		return nil, errors.New("expected driver and address")
	}
	ip, err := netip.ParseAddr(args[len(args)-1])
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
		return nil, errors.New("invalid device IP")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 || lines[0] == "" || lines[1] == "" {
		return nil, errors.New("invalid login file")
	}
	s := &session{ip: ip.String(), user: lines[0], password: lines[1]}
	switch {
	case len(args) == 2 && args[0] == "lg-swtg124as":
		s.console = newConsole("http://"+s.ip, "")
	case len(args) == 3 && args[0] == "nwa50ax-pro":
		s.ap = true
		s.console = newConsole("https://"+s.ip, args[1])
	default:
		return nil, errors.New("unknown device driver")
	}
	return s, nil
}

func (s *session) poll(ctx context.Context, full bool) (status.Report, error) {
	var err error
	if !s.loggedIn {
		if s.user == "" {
			return status.Report{}, errors.New("closed device session")
		}
		if s.ap {
			_, err = s.console.loginAP(ctx, s.user, s.password)
		} else {
			_, err = s.console.loginSwitch(ctx, s.user, s.password)
		}
		s.user, s.password = "", ""
		if err != nil {
			return status.Report{}, err
		}
		s.loggedIn = true
		full = true
	}
	var report status.Report
	if s.ap {
		report, err = readAP(ctx, s.console, full)
	} else {
		report, err = readSwitch(ctx, s.console, full)
	}
	if err != nil {
		return status.Report{}, err
	}
	if s.last.MAC != "" && report.MAC != s.last.MAC {
		return status.Report{}, errors.New("device identity changed")
	}
	if !full {
		if err := s.restoreAssociations(&report); err != nil {
			return status.Report{}, err
		}
	}
	report.Version, report.IP = 1, s.ip
	s.last = report
	return report, nil
}

// Only associations come from the preceding sample. In particular a down
// switch port loses its table immediately, even if the next read is fast too.
func (s *session) restoreAssociations(r *status.Report) error {
	previous := make(map[string]status.Port, len(s.last.Ports))
	for _, p := range s.last.Ports {
		previous[p.Name] = p
	}
	for i := range r.Ports {
		p := &r.Ports[i]
		old, ok := previous[p.Name]
		if !ok || p.Uplink != old.Uplink {
			return errors.New("unexpected device port")
		}
		delete(previous, p.Name)
		if s.ap {
			p.Label, p.MACs = old.Label, old.MACs
		} else if p.Up != nil && *p.Up && old.Up != nil && *old.Up {
			p.MACs = old.MACs
		}
	}
	if len(previous) != 0 {
		return errors.New("missing device port")
	}
	if s.ap {
		r.Clients = s.last.Clients
		r.Stats["Stations"] = s.last.Stats["Stations"]
	}
	return nil
}

func (s *session) close() {
	defer s.console.client.CloseIdleConnections()
	s.user, s.password = "", ""
	if !s.loggedIn {
		return
	}
	s.loggedIn = false
	path := "/logout.cgi"
	if s.ap {
		path = "/setuser.cgi?perform=logout"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = s.console.request(ctx, path, nil)
}

type console struct {
	base   string
	client *http.Client
}

func newConsole(base, pin string) *console {
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{}
	if strings.HasPrefix(base, "https:") {
		// Local devices use self-signed certificates. Trust only the exact
		// leaf provisioned for this device, never an arbitrary LAN peer.
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if pin != hex.EncodeToString(sum[:]) {
					return errors.New("device certificate mismatch")
				}
				return nil
			},
		}
	}
	return &console{base, &http.Client{
		Timeout: 5 * time.Second, Transport: transport, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *console) request(ctx context.Context, path string, form url.Values) ([]byte, error) {
	method := "GET"
	var body io.Reader
	if form != nil {
		method = "POST"
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", c.base)
		req.Header.Set("Referer", c.base+path)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if form != nil && path == "/" && resp.StatusCode == http.StatusFound {
		loc, err := resp.Location()
		const landing = "/ext-js/web-pages/index/index.html"
		if err != nil || loc.Scheme+"://"+loc.Host != c.base || loc.User != nil || loc.Path != landing {
			return nil, errors.New("unexpected login destination")
		}
		return c.request(ctx, landing, nil)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("device returned %d", resp.StatusCode)
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errors.New("invalid response size")
	}
	return b, nil
}

func (c *console) loginSwitch(ctx context.Context, user, password string) ([]byte, error) {
	// Match the challenge field and cookie set by the manufacturer's login
	// form. The switch still requires plain HTTP; the digest is not encryption.
	response := fmt.Sprintf("%x", md5.Sum([]byte(user+password)))
	u, _ := url.Parse(c.base)
	c.client.Jar.SetCookies(u, []*http.Cookie{{Name: "admin", Value: response, Path: "/"}})
	return c.request(ctx, "/login.cgi", url.Values{"username": {user}, "password": {password}, "language": {"EN"}, "Response": {response}})
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func (c *console) loginAP(ctx context.Context, user, password string) ([]byte, error) {
	page, err := c.request(ctx, "/", nil)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(strings.NewReader(string(page)))
	if err != nil {
		return nil, err
	}
	for n := range doc.Descendants() {
		if n.Data == "input" && attr(n, "name") == "CSRFToken" && attr(n, "value") != "" {
			return c.request(ctx, "/", url.Values{"username": {user}, "pwd": {password}, "password": {password}, "CSRFToken": {attr(n, "value")}})
		}
	}
	return nil, errors.New("missing AP sign-in form")
}
