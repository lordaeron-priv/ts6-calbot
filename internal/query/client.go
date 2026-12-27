// Package query ist der ServerQuery-Client ueber SSH.
//
// Design: FIFO-Pipeline — Kommandos gehen der Reihe nach raus, Antworten
// kommen in derselben Reihenfolge (Line-Protokoll). Notifies werden
// zwischen den Antwortzeilen erkannt und an den Handler gegeben.
// Bei Verbindungsabbruch erhalten alle ausstehenden Requests einen
// Fehler-Result (Lektion aus TS6-Admin: niemals Pending still droppen).
package query

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

func mustStderr(s *ssh.Session) io.Reader {
	r, err := s.StderrPipe()
	if err != nil {
		return strings.NewReader("")
	}
	return r
}

// hostKeyFingerprintSHA256 ist der Base64-SHA256-Fingerprint im
// OpenSSH-Format. StdEncoding enthaelt das Padding ("="); ssh-keygen
// und ssh-keyscan zeigen denselben Fingerprint ohne Padding an.
func hostKeyFingerprintSHA256(k ssh.PublicKey) string {
	h := sha256.Sum256(k.Marshal())
	return "SHA256:" + base64.StdEncoding.EncodeToString(h[:])
}

// canonicalHostKeySHA256 normalisiert Nutzereingaben und interne
// Fingerprints fuer den Vergleich: aeussere Leerzeichen und Base64-
// Padding am Ende sind nicht Teil des eigentlichen Fingerprints.
func canonicalHostKeySHA256(fp string) string {
	return strings.TrimRight(strings.TrimSpace(fp), "=")
}

func hostKeyEqualSHA256(got, want string) bool {
	return canonicalHostKeySHA256(got) == canonicalHostKeySHA256(want)
}

// Result einer Query-Antwort.
type Result struct {
	OK      bool
	Code    int
	Message string
	Rows    []map[string]string // eine map pro |-Zeile
}

// ErrDropped wird an Pending-Requests bei Verbindungsabbruch geliefert.
var ErrDropped = errors.New("query: Verbindung abgebrochen")

type pendingReq struct {
	line      string
	rows      []map[string]string
	done      chan Result
	abandoned bool // Aufrufer hat aufgegeben (Timeout) → Antwort verwerfen
}

// Client = eine ServerQuery-SSH-Verbindung.
type Client struct {
	host          string
	port          int
	user          string
	pass          string
	hostKeySHA256 string
	throttle      time.Duration

	sshC *ssh.Client
	sess *ssh.Session

	sendq    chan *pendingReq
	mu       sync.Mutex
	inflight []*pendingReq
	lastSent time.Time

	NotifyFunc func(name string, props map[string]string)
	DropFunc   func(err error)

	log    *slog.Logger
	closed chan struct{}
	once   sync.Once
}

// New baut den Client (noch nicht verbunden).
func New(host string, port int, user, pass, hostKeySHA256 string,
	throttleMs int, log *slog.Logger) *Client {
	return &Client{
		host: host, port: port, user: user, pass: pass,
		hostKeySHA256: hostKeySHA256,
		throttle:      time.Duration(throttleMs) * time.Millisecond,
		sendq:         make(chan *pendingReq, 256),
		closed:        make(chan struct{}),
		log:           log,
	}
}

// Connect baut die SSH-Verbindung + Query-Shell auf.
func (c *Client) Connect() error {
	var cb ssh.HostKeyCallback
	if c.hostKeySHA256 != "" {
		cb = func(_ string, _ net.Addr, k ssh.PublicKey) error {
			fp := hostKeyFingerprintSHA256(k)
			if !hostKeyEqualSHA256(fp, c.hostKeySHA256) {
				return fmt.Errorf("host-key mismatch: %s (erwartet %s)",
					canonicalHostKeySHA256(fp),
					canonicalHostKeySHA256(c.hostKeySHA256))
			}
			return nil
		}
	} else {
		cb = func(_ string, _ net.Addr, k ssh.PublicKey) error {
			fp := hostKeyFingerprintSHA256(k)
			c.log.Warn("host-key NICHT gepinnt — bitte in config.yaml setzen",
				"fingerprint", canonicalHostKeySHA256(fp))
			return nil
		}
	}
	sc := &ssh.ClientConfig{
		User:            c.user,
		Auth:            []ssh.AuthMethod{ssh.Password(c.pass)},
		HostKeyCallback: cb,
		Timeout:         15 * time.Second,
	}
	addr := fmt.Sprintf("%s:%d", c.host, c.port)
	cl, err := ssh.Dial("tcp", addr, sc)
	if err != nil {
		return fmt.Errorf("ssh dial %s: %w", addr, err)
	}
	sess, err := cl.NewSession()
	if err != nil {
		cl.Close()
		return fmt.Errorf("ssh session: %w", err)
	}
	in, err := sess.StdinPipe()
	if err != nil {
		cl.Close()
		return fmt.Errorf("ssh stdin: %w", err)
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		cl.Close()
		return fmt.Errorf("ssh stdout: %w", err)
	}
	if err := sess.Shell(); err != nil {
		cl.Close()
		return fmt.Errorf("query shell: %w", err)
	}
	c.sshC, c.sess = cl, sess

	go io.Copy(io.Discard, mustStderr(sess)) // stderr drainen
	go c.readLoop(out)
	go c.writeLoop(in)
	go c.keepalive()
	return nil
}

// Exec schickt ein Kommando und wartet auf die Antwort (max 30 s).
func (c *Client) Exec(cmd *Command) Result {
	req := &pendingReq{line: cmd.String(), done: make(chan Result, 1)}
	select {
	case c.sendq <- req:
	case <-c.closed:
		return Result{Code: -11, Message: ErrDropped.Error()}
	}
	select {
	case r := <-req.done:
		return r
	case <-time.After(30 * time.Second):
		c.mu.Lock()
		req.abandoned = true // bleibt in-flight → Antwort wird verworfen
		c.mu.Unlock()
		return Result{Code: -12, Message: "timeout"}
	}
}

// IsOpen meldet ob die Session steht.
func (c *Client) IsOpen() bool {
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

// Done liefert einen Channel der beim Abbruch geschlossen wird.
func (c *Client) Done() <-chan struct{} { return c.closed }

// readLoop parst Server-Antworten zeilenweise.
func (c *Client) readLoop(out interface{ Read([]byte) (int, error) }) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 1<<20), 4<<20) // lange Snapshot-Zeilen
	for sc.Scan() {
		line := strings.Trim(sc.Text(), "\r\n")
		if line == "" {
			continue
		}
		c.log.Debug("query <<", "line", line)
		if strings.HasPrefix(line, "notify") {
			c.dispatchNotify(line)
			continue
		}
		if strings.HasPrefix(line, "error ") {
			c.finishReq(line)
			continue
		}
		if strings.HasPrefix(line, "TS") || strings.HasPrefix(line, "Welcome") ||
			strings.HasPrefix(line, "TeamSpeak") {
			continue // Banner
		}
		c.mu.Lock()
		if len(c.inflight) > 0 {
			// FIFO: Zeilen gehoeren zum AELTESTEN ausstehenden
			// Request (seine Antwort laeuft gerade).
			c.inflight[0].rows = append(c.inflight[0].rows,
				parseRows(line)...)
		}
		c.mu.Unlock()
	}
	c.drop(fmt.Errorf("readLoop end: %w", sc.Err()))
}

// writeLoop serialisiert + drosselt die Ausgabe, haengt Requests
// in die In-Flight-FIFO.
func (c *Client) writeLoop(in interface{ Write([]byte) (int, error) }) {
	for {
		select {
		case req := <-c.sendq:
			if d := time.Since(c.lastSent); d < c.throttle {
				time.Sleep(c.throttle - d)
			}
			c.mu.Lock()
			c.inflight = append(c.inflight, req)
			c.mu.Unlock()
			c.log.Debug("query >>", "line", req.line)
			if _, err := in.Write([]byte(req.line + "\n")); err != nil {
				c.mu.Lock()
				c.inflight = c.inflight[:len(c.inflight)-1]
				c.mu.Unlock()
				c.drop(fmt.Errorf("write: %w", err))
				return
			}
			c.lastSent = time.Now()
		case <-c.closed:
			return
		}
	}
}

// dispatchNotify zerlegt eine Notify-Zeile.
func (c *Client) dispatchNotify(line string) {
	parts := strings.SplitN(line, " ", 2)
	name := parts[0]
	var props map[string]string
	if len(parts) == 2 {
		props = parseRow(parts[1])
	}
	if c.NotifyFunc != nil {
		go c.NotifyFunc(name, props) // Handler nicht im Reader blockieren
	}
}

// finishReq schliesst den aeltesten In-Flight-Request ab (FIFO).
func (c *Client) finishReq(line string) {
	props := parseRow(strings.TrimPrefix(line, "error "))
	code := atoi(props["id"])
	res := Result{OK: code == 0, Code: code, Message: unescape(props["msg"])}
	c.mu.Lock()
	if len(c.inflight) > 0 {
		req := c.inflight[0]
		c.inflight = c.inflight[1:]
		if !req.abandoned {
			res.Rows = req.rows
			req.done <- res
		}
	}
	c.mu.Unlock()
}

// keepalive haelt die Session offen (Query-Timeout vermeiden).
func (c *Client) keepalive() {
	t := time.NewTicker(4 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if r := c.Exec(&Command{Name: "version"}); !r.OK {
				c.drop(fmt.Errorf("keepalive: %s", r.Message))
				return
			}
		case <-c.closed:
			return
		}
	}
}

// drop meldet den Verbindungsabbruch + raeumt Pending auf.
func (c *Client) drop(err error) {
	c.once.Do(func() {
		close(c.closed)
		c.mu.Lock()
		for _, req := range c.inflight {
			if !req.abandoned {
				req.done <- Result{Code: -11, Message: ErrDropped.Error()}
			}
		}
		c.inflight = nil
		c.mu.Unlock()
		// Noch nicht gesendete Requests ebenfalls bedienen
		for {
			select {
			case n := <-c.sendq:
				n.done <- Result{Code: -11, Message: ErrDropped.Error()}
			default:
				goto done
			}
		}
	done:
		if c.sshC != nil {
			c.sshC.Close()
		}
		if c.DropFunc != nil {
			c.DropFunc(err)
		}
	})
}

// Close trennt die Session sauber.
func (c *Client) Close() { c.drop(errors.New("client close")) }
