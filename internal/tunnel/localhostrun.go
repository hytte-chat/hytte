package tunnel

// localhost.run: SSH reverse tunnel, built in (no extra binary), but the free
// tier is bandwidth-throttled. Adapted from goshs' --tunnel.

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const server = "localhost.run:22"

// HostKeyMismatchError is returned when localhost.run presents a host key
// that differs from the pinned one in known_hosts (possible MITM). Fatal.
type HostKeyMismatchError struct {
	Hostname       string
	KnownHostsFile string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf(
		"ssh: host key mismatch for %s — possible MITM attack. "+
			"If localhost.run legitimately rotated its key, delete %s and reconnect",
		e.Hostname, e.KnownHostsFile,
	)
}

type closeWriter interface {
	CloseWrite() error
}

// runLocalhostRun keeps a localhost.run tunnel open, reconnecting with
// backoff. It only returns on a host key mismatch.
func runLocalhostRun(localIP string, localPort int, useTLS bool, knownHostsFile string, onURL func(string)) error {
	backoff := 2 * time.Second
	for {
		started := time.Now()
		err := session(localIP, localPort, useTLS, knownHostsFile, onURL)
		var mismatch *HostKeyMismatchError
		if errors.As(err, &mismatch) {
			return err
		}
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second // it was healthy for a while; retry fast
		}
		log.Printf("tunnel: localhost.run: %v — reconnecting in %s", err, backoff)
		time.Sleep(backoff)
		backoff = min(backoff*2, 2*time.Minute)
	}
}

// session runs one tunnel connection until it drops.
func session(localIP string, localPort int, useTLS bool, knownHostsFile string, onURL func(string)) error {
	hostKeyCb, err := buildTOFUCallback(knownHostsFile)
	if err != nil {
		return fmt.Errorf("setting up host key verification: %w", err)
	}

	client, err := ssh.Dial("tcp", server, &ssh.ClientConfig{
		User:            "nokey",
		Auth:            []ssh.AuthMethod{ssh.Password("")},
		HostKeyCallback: hostKeyCb,
		Timeout:         10 * time.Second,
		BannerCallback:  func(string) error { return nil },
	})
	if err != nil {
		return fmt.Errorf("connecting to localhost.run: %w", err)
	}
	defer client.Close()

	// Register for forwarded-tcpip BEFORE the forward request: channels can
	// arrive as soon as it is accepted.
	chanCh := client.HandleChannelOpen("forwarded-tcpip")
	if chanCh == nil {
		return errors.New("could not register forwarded-tcpip handler")
	}

	// Send tcpip-forward directly instead of client.Listen() to avoid its
	// bind-address matching.
	ok, _, err := client.SendRequest("tcpip-forward", true, ssh.Marshal(struct {
		BindAddr string
		BindPort uint32
	}{"localhost", 80}))
	if err != nil || !ok {
		return fmt.Errorf("tcpip-forward request failed: %v", err)
	}

	// Ask localhost.run for machine-readable events instead of its
	// full-screen terminal UI. A "tunnel.registered" event carries the public
	// address; free domains rotate, which arrives as a new event.
	sess, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("opening session: %w", err)
	}
	defer sess.Close()
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return fmt.Errorf("opening session output: %w", err)
	}
	// Not sess.Start(): localhost.run never answers the exec request, and
	// Start blocks waiting for that reply. Fire it without want-reply.
	if _, err := sess.SendRequest("exec", false, ssh.Marshal(struct{ Command string }{"--output json"})); err != nil {
		return fmt.Errorf("starting session: %w", err)
	}

	urlCh := make(chan string, 1)
	go func() {
		found := false
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 1<<20) // events embed a QR code
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var evt struct {
				Type string `json:"type"`
				Data struct {
					Address string `json:"address"`
				} `json:"data"`
			}
			if json.Unmarshal([]byte(line), &evt) != nil ||
				!strings.HasSuffix(evt.Type, ".tunnel.registered") || evt.Data.Address == "" {
				continue
			}
			url := "https://" + evt.Data.Address
			if !found {
				urlCh <- url
				found = true
			} else {
				onURL(url) // domain rotated
			}
		}
	}()

	select {
	case url := <-urlCh:
		onURL(url)
	case <-time.After(20 * time.Second):
		return errors.New("timed out waiting for tunnel URL")
	}

	// Forward connections until the SSH connection dies (chanCh closes).
	for newChan := range chanCh {
		ch, reqs, err := newChan.Accept()
		if err != nil {
			continue
		}
		go ssh.DiscardRequests(reqs)
		go proxy(ch, localIP, localPort, useTLS)
	}
	return errors.New("connection closed")
}

func buildTOFUCallback(knownHostsFile string) (ssh.HostKeyCallback, error) {
	f, err := os.OpenFile(knownHostsFile, os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", knownHostsFile, err)
	}
	f.Close()

	cb, err := knownhosts.New(knownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", knownHostsFile, err)
	}

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := cb(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err
		}
		if len(keyErr.Want) > 0 {
			return &HostKeyMismatchError{Hostname: hostname, KnownHostsFile: knownHostsFile}
		}

		// Unknown host — trust on first use: pin the key and warn.
		f, err := os.OpenFile(knownHostsFile, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("writing to %s: %w", knownHostsFile, err)
		}
		defer f.Close()
		if _, err := fmt.Fprintln(f, knownhosts.Line([]string{hostname}, key)); err != nil {
			return fmt.Errorf("writing to %s: %w", knownHostsFile, err)
		}
		log.Printf("tunnel: pinned new host key for %s (%s) in %s", hostname, ssh.FingerprintSHA256(key), knownHostsFile)
		log.Printf("tunnel: verify with: ssh-keyscan localhost.run 2>/dev/null | ssh-keygen -l -f -")
		return nil
	}, nil
}

// proxy pipes one forwarded connection to the local server. localhost.run
// terminates TLS and forwards plain HTTP, so with useTLS the local leg is
// re-encrypted; the certificate is not verified since it is usually
// self-signed and the connection never leaves this host.
func proxy(remote ssh.Channel, localIP string, localPort int, useTLS bool) {
	defer remote.Close()
	addr := net.JoinHostPort(localIP, strconv.Itoa(localPort))
	var local net.Conn
	var err error
	if useTLS {
		dialer := &tls.Dialer{
			NetDialer: &net.Dialer{Timeout: 5 * time.Second},
			Config:    &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- loopback origin, usually self-signed
		}
		local, err = dialer.Dial("tcp", addr)
	} else {
		local, err = net.DialTimeout("tcp", addr, 5*time.Second)
	}
	if err != nil {
		log.Printf("tunnel: dialing local server failed: %v", err)
		return
	}
	defer local.Close()

	done := make(chan struct{}, 2)
	go func() {
		io.Copy(local, remote)
		if cw, ok := local.(closeWriter); ok {
			cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		io.Copy(remote, local)
		remote.CloseWrite()
		done <- struct{}{}
	}()
	<-done
	<-done
}
