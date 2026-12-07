package tools

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"scriptpanel/internal/engine"
	"scriptpanel/internal/logging"
)

// 网络错误可能回显整个 URL、请求头或响应行。日志只记录操作、主机和结构化原因。
func requestError(operation string, target *url.URL, err error) error {
	summary := operation
	if target != nil && target.Hostname() != "" {
		summary += " (" + target.Hostname() + ")"
	}
	var timeout net.Error
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var errno syscall.Errno
	switch {
	case errors.Is(err, context.Canceled):
		summary += ": request cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		summary += ": request timed out"
	case errors.As(err, &dns):
		summary += ": DNS lookup failed"
	case errors.As(err, &cert):
		summary += ": TLS certificate verification failed"
	case errors.As(err, &errno):
		summary += ": " + errno.Error()
	}
	return engine.WithDiagnostic(err, summary)
}

func webURL(s string, secure bool) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, engine.WithDiagnostic(err, "invalid request URL")
	}
	if u.Host == "" || !(u.Scheme == "https" || !secure && u.Scheme == "http") {
		return nil, engine.WithDiagnostic(fmt.Errorf("invalid request URL or scheme %q", s), "invalid request URL or scheme")
	}
	return u, nil
}

func requestAddress(p map[string]any) (*url.URL, error) {
	var u *url.URL
	var err error
	if _, ok := p["url"]; ok {
		if p["base"] != nil || p["path"] != nil {
			return nil, errors.New("url and base/path are mutually exclusive")
		}
		raw, e := paramText(p, "url")
		if e != nil {
			return nil, e
		}
		u, err = webURL(raw, false)
	} else {
		base, e := paramText(p, "base")
		if e != nil {
			return nil, e
		}
		baseURL, e := webURL(base, false)
		if e != nil {
			return nil, e
		}
		path, ok := p["path"].(string)
		if !ok {
			return nil, errors.New("path must be a string")
		}
		relative, e := url.Parse(path)
		if e != nil {
			return nil, engine.WithDiagnostic(e, "invalid request path")
		}
		if relative.IsAbs() || relative.Host != "" {
			return nil, errors.New("path must be a relative URL")
		}
		u, err = webURL(baseURL.ResolveReference(relative).String(), false)
	}
	if err != nil {
		return nil, err
	}
	if p["query"] != nil {
		query, ok := p["query"].(map[string]any)
		if !ok {
			return nil, errors.New("query must be a map")
		}
		pairs := u.Query()
		for key, value := range query {
			values, ok := value.([]any)
			if !ok {
				values = []any{value}
			}
			for _, item := range values {
				if item != nil {
					text, err := webText(item)
					if err != nil {
						return nil, err
					}
					pairs.Add(key, text)
				}
			}
		}
		u.RawQuery = pairs.Encode()
	}
	return u, nil
}

func webText(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func (r *Runtime) sendRequest(ctx context.Context, client *http.Client, p map[string]any) (any, error) {
	u, err := requestAddress(p)
	if err != nil {
		return nil, err
	}
	method, err := paramText(p, "method")
	if err != nil {
		return nil, err
	}
	var body io.Reader
	jsonBody := false
	switch v := p["body"].(type) {
	case nil:
	case string:
		body = strings.NewReader(v)
	case []byte:
		body = bytes.NewReader(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
		jsonBody = true
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, requestError("httpRequest: invalid method or request URL", u, err)
	}
	if p["headers"] != nil {
		headers, ok := p["headers"].(map[string]any)
		if !ok {
			return nil, errors.New("headers must be a map")
		}
		for name, v := range headers {
			values, ok := v.([]any)
			if !ok {
				values = []any{v}
			}
			for _, value := range values {
				s, err := webText(value)
				if err != nil {
					return nil, err
				}
				if strings.EqualFold(name, "Host") {
					req.Host = s
				} else {
					req.Header.Add(name, s)
				}
			}
		}
	}
	if jsonBody && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError("could not send HTTP request", u, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, requestError("could not read HTTP response", u, err)
	}
	headers := map[string]any{}
	for k, vs := range resp.Header {
		var value any
		if len(vs) == 1 {
			value = vs[0]
		} else {
			items := make([]any, len(vs))
			for i, v := range vs {
				items[i] = v
			}
			value = items
		}
		headers[k] = value
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 600 && r.OnDiagnostic != nil {
		level := logging.Warn
		if resp.StatusCode >= 500 {
			level = logging.Error
		}
		status := fmt.Errorf("httpRequest: HTTP %d", resp.StatusCode)
		r.OnDiagnostic(level, engine.DiagnosticLogText(status))
	}
	return map[string]any{"statusCode": resp.StatusCode, "headers": headers, "body": data}, nil
}

func safeDownloadName(s string) bool {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\:<>\"|?*") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	base, _, _ := strings.Cut(strings.ToUpper(s), ".")
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if digit, ok := strings.CutPrefix(base, prefix); ok && len([]rune(digit)) == 1 && strings.Contains("123456789¹²³", digit) {
			return false
		}
	}
	return true
}

func serverFilename(resp *http.Response) string {
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && safeDownloadName(params["filename"]) {
		return params["filename"]
	}
	// 在拆分路径后解码，以免将编码后的斜杠误认为新的路径起点。
	p := resp.Request.URL.EscapedPath()
	s, err := url.PathUnescape(p[strings.LastIndex(p, "/")+1:])
	if err == nil && safeDownloadName(s) {
		return s
	}
	return ""
}

func getDownload(ctx context.Context, client *http.Client, location *url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return nil, requestError("could not create download request", location, err)
	}
	// 校验的是远端发布的文件字节，网络库不应透明地改变内容编码。
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError("could not send download request", location, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("download failed with HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// 已写入临时文件的字节数按时间节流。首块和最后一块即使不足一个周期也及时报告。
type downloadProgress struct {
	emit                  func(int64, int64)
	done, total, reported int64
	last                  time.Time
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	n := len(data)
	p.done += int64(n)
	now := time.Now()
	if n > 0 && (p.reported == 0 || now.Sub(p.last) >= 150*time.Millisecond) {
		p.emit(p.done, p.total)
		p.reported, p.last = p.done, now
	}
	return n, nil
}

func copyDownload(dst io.Writer, src io.Reader, total int64, emit func(int64, int64)) error {
	if emit == nil {
		_, err := io.Copy(dst, src)
		return err
	}
	progress := downloadProgress{emit: emit, total: total}
	emit(0, total)
	n, err := io.Copy(io.MultiWriter(dst, &progress), src)
	if n != progress.reported {
		emit(n, total)
	}
	return err
}

func (r *Runtime) performDownload(ctx context.Context, client *http.Client, p map[string]any) (any, error) {
	raw, err := paramText(p, "url")
	if err != nil {
		return nil, err
	}
	mainURL, err := webURL(raw, true)
	if err != nil {
		return nil, err
	}
	replace, err := boolParam(p, "overwrite", false)
	if err != nil {
		return nil, err
	}
	check, err := downloadChecksum(p)
	if err != nil {
		return nil, err
	}
	var name string
	if p["name"] != nil {
		name, err = paramText(p, "name")
		if err != nil {
			return nil, err
		}
		if !safeDownloadName(name) {
			return nil, fmt.Errorf("invalid download filename %q", name)
		}
	}
	var directory string
	if p["destination"] != nil {
		dir, e := paramText(p, "destination")
		if e != nil {
			return nil, e
		}
		directory, err = filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
	}
	resp, err := getDownload(ctx, client, mainURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	original := serverFilename(resp)
	var allocated temporaryDir
	isTemp := directory == ""
	if isTemp {
		// 与 createTempDirectory 一样，只有提交成功才转交给工作流清理。
		var parent string
		parent, err = filepath.Abs(os.TempDir())
		if err == nil {
			allocated, err = newTemporaryDir(parent)
			directory = allocated.path
		}
	} else {
		err = os.MkdirAll(directory, 0755)
	}
	if err != nil {
		return nil, err
	}
	keep := false
	if isTemp {
		defer func() {
			if !keep {
				os.Remove(directory)
			}
		}()
	}
	partial, err := os.CreateTemp(directory, ".scriptpanel-download-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(partial.Name())
	defer partial.Close()
	if name == "" {
		name = original
		if name == "" {
			name = strings.TrimPrefix(filepath.Base(partial.Name()), ".scriptpanel-")
		}
	}
	dest := filepath.Join(directory, name)
	if !replace {
		_, e := os.Lstat(dest)
		if e == nil {
			return nil, engine.WithDiagnostic(fmt.Errorf("download destination already exists: %q", dest), "download destination already exists")
		}
		if !os.IsNotExist(e) {
			return nil, requestError("could not check download destination", mainURL, e)
		}
	}
	var output io.Writer = partial
	if check != nil {
		output = io.MultiWriter(partial, check.digest)
	}
	if err = copyDownload(output, checkedReader{ctx, resp.Body}, resp.ContentLength, r.OnDownloadProgress); err != nil {
		return nil, requestError("could not transfer download", mainURL, err)
	}
	if err = resp.Body.Close(); err != nil {
		return nil, requestError("could not close download response", mainURL, err)
	}
	if check != nil && check.manifest != nil {
		res, e := getDownload(ctx, client, check.manifest)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		check.expected, err = check.matchManifest(res.Body, original)
		if err != nil {
			return nil, requestError("could not read or match the checksum manifest", check.manifest, err)
		}
	}
	if check != nil && check.expected != hex.EncodeToString(check.digest.Sum(nil)) {
		return nil, fmt.Errorf("%s checksum mismatch", check.label)
	}
	if err = partial.Sync(); err != nil {
		return nil, err
	}
	if err = partial.Close(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = atomicMove(partial.Name(), dest, replace); err != nil {
		return nil, requestError("could not save download", mainURL, err)
	}
	result := map[string]any{"path": dest}
	if isTemp {
		keep = true
		r.temporary = append(r.temporary, allocated)
		result["tempDirectory"] = directory
	}
	return result, nil
}

func (r *Runtime) httpTool(ctx context.Context, name string, p map[string]any) (any, error) {
	ctx, cancel, err := withTimeout(ctx, p)
	if err != nil {
		return nil, err
	}
	defer cancel()
	follow, err := boolParam(p, "followRedirects", true)
	if err != nil {
		return nil, err
	}
	download := name == "downloadFile"
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if !follow {
			return http.ErrUseLastResponse
		}
		if download && req.URL.Scheme != "https" {
			return errors.New("downloads only allow HTTPS redirects")
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	if download {
		return r.performDownload(ctx, client, p)
	}
	if name == "httpRequest" {
		return r.sendRequest(ctx, client, p)
	}
	return nil, fmt.Errorf("unknown network tool %q", name)
}
