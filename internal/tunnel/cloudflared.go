package tunnel

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var trycloudflareURL = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// runCloudflared runs `cloudflared tunnel --url ...` (a Cloudflare "quick
// tunnel": no account, random *.trycloudflare.com URL) and restarts it with
// backoff whenever it exits.
func runCloudflared(bin, localIP string, localPort int, useTLS bool, onURL func(string)) error {
	backoff := 2 * time.Second
	for {
		started := time.Now()
		err := cloudflaredOnce(bin, localIP, localPort, useTLS, onURL)
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		log.Printf("tunnel: cloudflared: %v — restarting in %s", err, backoff)
		time.Sleep(backoff)
		backoff = min(backoff*2, 2*time.Minute)
	}
}

// cloudflaredArgs builds the quick-tunnel command line. A TLS-enabled hytte
// usually runs a self-signed certificate, so origin verification is skipped;
// the public leg is still TLS-terminated by Cloudflare.
func cloudflaredArgs(localIP string, localPort int, useTLS bool) []string {
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	args := []string{"tunnel", "--no-autoupdate",
		"--url", fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(localIP, strconv.Itoa(localPort)))}
	if useTLS {
		args = append(args, "--no-tls-verify")
	}
	return args
}

func cloudflaredOnce(bin, localIP string, localPort int, useTLS bool, onURL func(string)) error {
	cmd := exec.Command(bin, cloudflaredArgs(localIP, localPort, useTLS)...)
	// cloudflared logs (including the URL) to stderr.
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var tail []string // last lines, reported if it dies before giving a URL
	url, announced := "", false
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case url == "":
			if u := trycloudflareURL.FindString(line); u != "" {
				url = u
				continue
			}
			tail = append(tail, line)
			if len(tail) > 5 {
				tail = tail[1:]
			}
		case !announced && strings.Contains(line, "Registered tunnel connection"):
			// Only now is the edge actually routing to us. Announcing earlier
			// invites lookups before the DNS record exists, and resolvers
			// then cache the NXDOMAIN.
			announced = true
			onURL(url)
			log.Printf("tunnel: if the URL doesn't resolve yet, give DNS a minute (or flush your resolver cache)")
		case strings.Contains(line, " ERR "):
			log.Printf("tunnel: cloudflared: %s", line)
		}
	}
	io.Copy(io.Discard, out)
	err = cmd.Wait()
	if url == "" {
		for _, l := range tail {
			log.Printf("tunnel: cloudflared: %s", l)
		}
		return fmt.Errorf("exited before providing a URL (%v)", err)
	}
	return fmt.Errorf("exited (%v)", err)
}

// RunNamed runs a named Cloudflare tunnel (`cloudflared tunnel run`) using
// token, passed via TUNNEL_TOKEN in the child environment so it stays out of
// ps (Phase 7.3). Requires cloudflared installed.
func RunNamed(token, domain string, onURL func(string)) error {
	bin, err := exec.LookPath("cloudflared")
	if err != nil {
		return fmt.Errorf("cloudflared is required for --tunnel-token (install: %s)", CloudflaredDownloadURL)
	}
	log.Printf("tunnel: using named Cloudflare tunnel for %s (%s)", domain, bin)
	backoff := 2 * time.Second
	for {
		started := time.Now()
		err := cloudflaredNamedOnce(bin, token, domain, onURL)
		if time.Since(started) > time.Minute {
			backoff = 2 * time.Second
		}
		log.Printf("tunnel: cloudflared: %v — restarting in %s", err, backoff)
		time.Sleep(backoff)
		backoff = min(backoff*2, 2*time.Minute)
	}
}

func cloudflaredNamedOnce(bin, token, domain string, onURL func(string)) error {
	cmd := exec.Command(bin, "tunnel", "--no-autoupdate", "run")
	// I-2: pass a minimal environment so HYTTE_* secrets are not inherited by cloudflared.
	env := []string{"TUNNEL_TOKEN=" + token}
	for _, k := range []string{"PATH", "HOME", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var tail []string
	announced := false
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case !announced && strings.Contains(line, "Registered tunnel connection"):
			announced = true
			onURL("https://" + domain)
		case strings.Contains(line, " ERR "):
			log.Printf("tunnel: cloudflared: %s", line)
		default:
			if !announced {
				tail = append(tail, line)
				if len(tail) > 5 {
					tail = tail[1:]
				}
			}
		}
	}
	io.Copy(io.Discard, out)
	err = cmd.Wait()
	if !announced {
		for _, l := range tail {
			log.Printf("tunnel: cloudflared: %s", l)
		}
		return fmt.Errorf("exited before connecting (%v)", err)
	}
	return fmt.Errorf("exited (%v)", err)
}
