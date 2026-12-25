package pasteparse

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// CurlLine is the first command line of lines (comments and blank lines aside) when it runs curl, after any
// variables set for it: its first line and the words after curl.
func CurlLine(lines []shellcmd.Line) (start int, args []string, ok bool) {
	for _, l := range lines {
		if t := strings.TrimSpace(l.Text); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		segs, ok := shellcmd.Split(l.Text)
		if !ok || len(segs) == 0 {
			return 0, nil, false
		}
		words := segs[0].Words
		i := shellcmd.CommandIndex(words, map[string]string{})
		if i < 0 || filepath.Base(words[i]) != "curl" {
			return 0, nil, false
		}
		return l.Start, words[i+1:], true
	}
	return 0, nil, false
}

// curlQuiet are the curl options (short ones also run together, -sSL) that say nothing about the provider: left out
// without a note. -X / --request take a value, also left out.
var curlQuiet = lazyre.New(`^(-[sSivNL]+|--silent|--show-error|--no-buffer|--compressed|--location)$`)

// curlValued are the curl options that take a value (the ones read among them), so a value is not read as the URL.
var curlValued = []string{"-u", "--user", "-A", "--user-agent", "-e", "--referer", "-b", "--cookie", "-c", "--cookie-jar",
	"-o", "--output", "-m", "--max-time", "--connect-timeout", "-w", "--write-out", "-F", "--form", "--form-string",
	"--data-urlencode", "--data-ascii", "-T", "--upload-file", "--cacert", "--capath", "-E", "--cert", "--cert-type",
	"--key", "--key-type", "--pass", "--resolve", "--connect-to", "--retry", "--retry-delay", "--retry-max-time", "-r",
	"--range", "-K", "--config", "--oauth2-bearer", "-U", "--proxy-user", "--proxy-header", "--limit-rate",
	"--max-filesize", "--interface", "--unix-socket", "-Y", "--speed-limit", "-y", "--speed-time", "-z", "--time-cond",
	"--aws-sigv4", "-H", "--header", "-d", "--data", "--data-raw", "--data-binary", "--json", "-x", "--proxy", "--noproxy",
	"-X", "--request", "--url"}

// CurlRequest is what a curl command says: its URL, headers (as written), body, proxy and bypass list (with the
// option each was given by), and the options it does not use.
type CurlRequest struct {
	URL, Body, Proxy, ProxyOpt, NoProxy, NoProxyOpt string
	Headers                                         []string
	Unused                                          []string
}

// ReadCurl reads curl's arguments. The URL is --url's, else the first argument that is no option and has a scheme,
// else the first one that is no option.
func ReadCurl(args []string) CurlRequest {
	var c CurlRequest
	var plain []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		opt, value, attached := a, "", false
		if len(a) > 2 && a[0] == '-' && a[1] != '-' && slices.Contains(curlValued, a[:2]) {
			opt, value, attached = a[:2], a[2:], true // -Hname: value
		}
		if !attached && slices.Contains(curlValued, opt) && i+1 < len(args) {
			i++
			value = args[i]
		}
		switch {
		case opt == "--url":
			c.URL = value
		case opt == "-H" || opt == "--header":
			c.Headers = append(c.Headers, value)
		case opt == "-d" || opt == "--data" || opt == "--data-raw" || opt == "--data-binary" || opt == "--json":
			c.Body = value
		case opt == "-x" || opt == "--proxy":
			c.Proxy, c.ProxyOpt = value, opt
		case opt == "--noproxy":
			c.NoProxy, c.NoProxyOpt = value, opt
		case opt == "-X" || opt == "--request" || curlQuiet.MatchString(a):
		case strings.HasPrefix(a, "--"):
			name, _, _ := strings.Cut(opt, "=") // --opt=value is no curl syntax, and the value may be a secret
			c.Unused = append(c.Unused, name)
		case strings.HasPrefix(a, "-") && len(a) > 1:
			c.Unused = append(c.Unused, a[:2])
		default:
			plain = append(plain, a)
		}
	}
	if c.URL == "" {
		if i := slices.IndexFunc(plain, func(w string) bool { return strings.Contains(w, "://") }); i >= 0 {
			c.URL = plain[i]
		} else if len(plain) > 0 {
			c.URL = plain[0]
		}
	}
	return c
}
