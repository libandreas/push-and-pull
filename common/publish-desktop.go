//go:build ignore

// Run from the project root with Go on Windows or Linux.
// Submit MSIX and Snap packages independently for release after certification.
// Use -check for offline selection only.
// Use -login to replace a saved login without uploading.
// The project .env stores SNAPCRAFT_TOKEN in plain text. Keep it private.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-macaroon-bakery/macaroon-bakery/v3/bakery"
	"github.com/go-macaroon-bakery/macaroon-bakery/v3/httpbakery"
	"github.com/juju/webbrowser"
	"go.yaml.in/yaml/v3"
)

const service = "dashboard.snapcraft.io"
const releaseChannel = "latest/stable"

var missingReleasePermission = errors.New("Snap Store token lacks package_release permission")

var tokenLine = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?SNAPCRAFT_TOKEN[ \t]*=[ \t]*([^\r\n]*)`)

func readEnv() ([]byte, error) {
	data, err := os.ReadFile(".env")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func saveToken(token string) error {
	if strings.ContainsAny(token, "\r\n") {
		return errors.New("invalid multiline Snap Store token")
	}
	data, err := readEnv()
	if err != nil {
		return err
	}
	bom := []byte("\xef\xbb\xbf")
	body := bytes.TrimPrefix(data, bom)
	line := []byte("SNAPCRAFT_TOKEN=" + token)
	if tokenLine.Match(body) {
		body = tokenLine.ReplaceAllLiteral(body, line)
	} else {
		nl := "\n"
		if bytes.Contains(body, []byte("\r\n")) {
			nl = "\r\n"
		}
		if len(body) > 0 && body[len(body)-1] != '\n' {
			body = append(body, nl...)
		}
		body = append(append(body, line...), nl...)
	}
	if bytes.HasPrefix(data, bom) {
		body = append(bom, body...)
	}
	tmp, err := os.CreateTemp(".", ".env.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(body)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), ".env")
}

func main() {
	check := flag.Bool("check", false, "Show project and Snap selection without reading credentials or connecting")
	login := flag.Bool("login", false, "Sign in again using the browser")
	flag.Parse()
	if err := authenticate(*login, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Candid long polling can outlast the gateway timeout. Retry only reads.
type loginTransport struct{}

func (loginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil || req.Method != http.MethodGet || resp.StatusCode != http.StatusGatewayTimeout || attempt >= 5 {
			return resp, err
		}
		resp.Body.Close()
		fmt.Println("Canonical |", resp.Status, "| retrying login status")
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func authenticate(login, check bool) error {
	_, source, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(source) {
		return fmt.Errorf("cannot locate publish-desktop.go from %q; run the publisher without -trimpath", source)
	}
	projectRoot := filepath.Dir(filepath.Dir(source))
	if _, err := os.Stat(filepath.Join(projectRoot, "go.mod")); err != nil {
		return err
	}
	if err := os.Chdir(projectRoot); err != nil {
		return err
	}
	fmt.Println("Publish project |", projectRoot)
	if login {
		return publishSnap(login, check)
	}
	windows := make(chan error, 1)
	go func() {
		windows <- publishWindows(check)
	}()
	snapErr := publishSnap(login, check)
	if snapErr != nil {
		fmt.Fprintln(os.Stderr, "Snap Store |", snapErr)
	}
	storeErr := <-windows
	if storeErr != nil {
		fmt.Fprintln(os.Stderr, "Microsoft Store |", storeErr)
	}
	if snapErr != nil || storeErr != nil {
		return errors.New("Publish Desktop completed with errors")
	}
	return nil
}

func publishSnap(login, check bool) error {
	data, err := os.ReadFile("snap/snapcraft.yaml.in")
	if err != nil {
		return err
	}
	var config struct {
		Name, Title string
		Apps        map[string]struct{ Desktop string }
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return err
	}
	name := config.Name
	if !regexp.MustCompile("^[a-z0-9][a-z0-9-]*$").MatchString(name) {
		return fmt.Errorf("invalid snap name %q", name)
	}
	fmt.Println("Publish Desktop | Snap Store |", name)
	app := config.Apps[name]
	desktop, err := os.ReadFile(app.Desktop + ".in")
	if err != nil {
		return err
	}
	displayName := regexp.MustCompile(`(?m)^Name=([^\r\n]+)`).FindSubmatch(desktop)
	if displayName == nil {
		return fmt.Errorf("missing Name in %s.in", app.Desktop)
	}
	separators := regexp.MustCompile(`[^a-z0-9]+`)
	pkgName := strings.Trim(separators.ReplaceAllString(strings.ToLower(string(displayName[1])), "-"), "-")
	if pkgName == "" {
		return fmt.Errorf("invalid package filename from Name in %s.in", app.Desktop)
	}
	files, err := os.ReadDir("dist")
	if err != nil {
		return err
	}
	// Older builds used the store title or the registered snap name.
	legacyName := strings.Trim(separators.ReplaceAllString(strings.ToLower(config.Title), "-"), "-")
	pattern := regexp.MustCompile(`^([a-z0-9-]+)_([0-9]{1,2})[.]([0-9]{1,2})[.]([0-9]{1,5})_amd64[.]snap$`)
	var path string
	latest := -1
	for _, file := range files {
		m := pattern.FindStringSubmatch(file.Name())
		if m == nil || (m[1] != pkgName && m[1] != name && m[1] != legacyName) || !file.Type().IsRegular() {
			continue
		}
		year, _ := strconv.Atoi(m[2])
		month, _ := strconv.Atoi(m[3])
		counter, _ := strconv.Atoi(m[4])
		version := (year*100+month)*100000 + counter
		if version > latest || (version == latest && m[1] == pkgName) {
			latest, path = version, filepath.Join("dist", file.Name())
		}
	}
	if path == "" {
		if !login {
			return fmt.Errorf("no matching amd64 Snap for %s in dist", pkgName)
		}
	} else {
		fmt.Println("Selected package |", path)
	}

	if check {
		return nil
	}
	var token string
	if !login {
		data, err := readEnv()
		if err != nil {
			return err
		}
		if match := tokenLine.FindSubmatch(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))); match != nil {
			token = strings.Trim(strings.TrimSpace(string(match[1])), "'\"")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if token != "" {
		status, err := verify(ctx, token)
		if err == nil {
			return uploadSnap(name, path, token)
		}
		if status != http.StatusUnauthorized && !errors.Is(err, missingReleasePermission) {
			return err
		}
		fmt.Println(err)
	}
	fmt.Println("Requesting a package-scoped login from Canonical...")
	request := map[string]any{
		"description": "Publish Desktop / " + name,
		"packages":    []map[string]string{{"name": name}},
		"permissions": []string{"package_access", "package_upload", "package_release"},
		"expires":     time.Now().UTC().AddDate(0, 0, 365).Format(time.RFC3339),
	}
	var root struct{ Macaroon string }
	if _, err := storeRequest(ctx, "", request, "", &root); err != nil {
		return err
	}
	var mac bakery.Macaroon
	if err := json.Unmarshal([]byte(root.Macaroon), &mac); err != nil {
		return err
	}
	client := httpbakery.NewClient()
	client.Client.Transport = loginTransport{}
	client.Client.Timeout = 5 * time.Minute
	client.AddInteractor(httpbakery.WebBrowserInteractor{OpenWebBrowser: func(u *url.URL) error {
		if u.Scheme != "https" {
			return errors.New("login requires HTTPS")
		}
		fmt.Println("Complete Ubuntu One login in your browser. Waiting up to five minutes...")
		var launcher, hint string
		switch runtime.GOOS {
		case "linux":
			launcher = "sensible-browser"
			hint = "On Ubuntu or Debian, run: sudo apt install sensible-utils"
		case "windows":
			launcher = "cmd.exe"
			hint = `Add %SystemRoot%\System32 to Path and restart VS Code or your terminal.`
		}
		if launcher != "" {
			if _, err := exec.LookPath(launcher); err != nil {
				if errors.Is(err, exec.ErrNotFound) {
					return fmt.Errorf("command not found: %s\n%w\n%s", launcher, err, hint)
				}
				return err
			}
		}
		return webbrowser.Open(u)
	}})
	discharges, err := client.DischargeAll(ctx, &mac)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(discharges)
	if err != nil {
		return err
	}
	var exchange struct{ Macaroon string }
	if _, err := storeRequest(ctx, "/exchange", struct{}{}, base64.URLEncoding.EncodeToString(payload), &exchange); err != nil {
		return err
	}
	if exchange.Macaroon == "" {
		return errors.New("empty Snap Store token")
	}
	if _, err := verify(ctx, exchange.Macaroon); err != nil {
		return err
	}
	if err := saveToken(exchange.Macaroon); err != nil {
		return err
	}
	fmt.Println("Saved verified SNAPCRAFT_TOKEN in .env |", name)
	if !login {
		return uploadSnap(name, path, exchange.Macaroon)
	}
	return nil
}

const storeHost = "https://manage.devcenter.microsoft.com"

// To enable Microsoft Store publishing, link an Entra tenant in Partner Center
// under Account settings > Tenants. Add the Entra application in User management
// with the Manager role and create a client secret.
// Set the three variables below in the environment or in one shared local file:
// Linux: $XDG_CONFIG_HOME/publish-desktop/.env (default ~/.config/publish-desktop/.env)
// Windows: %AppData%\publish-desktop\.env
// Use one KEY=value per line. Use the secret value, not its ID. Keep it private.
func storeCredentials() (url.Values, error) {
	values := map[string]string{}
	for _, key := range []string{"MICROSOFT_TENANT_ID", "MICROSOFT_CLIENT_ID", "MICROSOFT_CLIENT_SECRET"} {
		values[key] = os.Getenv(key)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "publish-desktop", ".env")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if current, known := values[key]; ok && known && current == "" {
			values[key] = strings.Trim(strings.TrimSpace(value), "'\"")
		}
	}
	for key, value := range values {
		if strings.TrimSpace(value) == "" {
			fmt.Printf("Microsoft Store | Skipped | missing %s in the environment or %s\n", key, path)
			return nil, nil
		}
	}
	return url.Values{
		"tenant":        {values["MICROSOFT_TENANT_ID"]},
		"client_id":     {values["MICROSOFT_CLIENT_ID"]},
		"client_secret": {values["MICROSOFT_CLIENT_SECRET"]},
		"grant_type":    {"client_credentials"},
		"resource":      {storeHost},
	}, nil
}

func storeResponse(req *http.Request, result any) error {
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		var failure *url.Error
		if errors.As(err, &failure) {
			return failure.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, err := io.ReadAll(resp.Body)
		return errors.Join(fmt.Errorf("%s %s: %s\n%s", req.Method, req.URL.Path, resp.Status, data), err)
	}
	if result == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	return decoder.Decode(result)
}

func publishWindows(check bool) error {
	var form url.Values
	if !check {
		var err error
		form, err = storeCredentials()
		if err != nil || form == nil {
			return err
		}
	}
	data, err := os.ReadFile("desktop/AppxManifest.xml")
	if err != nil {
		return err
	}
	var manifest struct {
		Identity struct {
			Name string `xml:"Name,attr"`
		}
		App struct {
			ID         string `xml:"Id,attr"`
			Executable string `xml:"Executable,attr"`
		} `xml:"Applications>Application"`
	}
	if err := xml.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.Identity.Name == "" || manifest.App.ID == "" {
		return errors.New("missing MSIX identity or application ID in desktop/AppxManifest.xml")
	}
	executable := manifest.App.Executable
	pkgName := strings.TrimSuffix(executable, filepath.Ext(executable))
	if pkgName == "" || filepath.Base(executable) != executable {
		return fmt.Errorf("invalid MSIX executable %q in desktop/AppxManifest.xml", executable)
	}
	files, err := os.ReadDir("dist")
	if err != nil {
		return err
	}
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(pkgName) + "_([0-9]+[.][0-9]+[.][0-9]+[.]0)_(x64|arm64)[.]msix$")
	var version string
	var packages []string
	var latest int64 = -1
	for _, file := range files {
		m := pattern.FindStringSubmatch(file.Name())
		if m == nil || !file.Type().IsRegular() {
			continue
		}
		var number int64
		for _, part := range strings.Split(m[1], ".")[:3] {
			n, err := strconv.ParseUint(part, 10, 16)
			if err != nil {
				return fmt.Errorf("%s: %w", file.Name(), err)
			}
			number = number*65536 + int64(n)
		}
		if number > latest {
			latest, version, packages = number, m[1], nil
		}
		if number == latest {
			packages = append(packages, file.Name())
		}
	}
	if len(packages) == 0 {
		return fmt.Errorf("no MSIX for %s in dist", pkgName)
	}
	fmt.Println("Microsoft Store |", manifest.Identity.Name, "|", strings.Join(packages, ", "))
	if check {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	endpoint := "https://login.microsoftonline.com/" + url.PathEscape(form.Get("tenant")) + "/oauth2/token"
	form.Del("tenant")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var auth struct {
		Token string `json:"access_token"`
	}
	if err := storeResponse(req, &auth); err != nil {
		return err
	}
	if auth.Token == "" {
		return errors.New("missing Microsoft access token")
	}
	api := func(method, path string, body, result any) error {
		var payload io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				return err
			}
			payload = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, storeHost+"/v1.0/my/"+path, payload)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+auth.Token)
		req.Header.Set("Content-Type", "application/json")
		return storeResponse(req, result)
	}
	var product string
	for next := "applications?top=100"; next != "" && product == ""; {
		var page struct {
			Next  string `json:"@nextLink"`
			Value []struct {
				ID, PackageIdentityName       string
				PendingApplicationSubmission *struct{ ID string }
			}
		}
		if err := api("GET", next, nil, &page); err != nil {
			return err
		}
		for _, app := range page.Value {
			if app.PackageIdentityName != manifest.Identity.Name {
				continue
			}
			if pending := app.PendingApplicationSubmission; pending != nil && pending.ID != "" {
				return fmt.Errorf("%s: skipped, existing submission %s", app.ID, pending.ID)
			}
			product = app.ID
			break
		}
		next = page.Next
	}
	if product == "" {
		return fmt.Errorf("no Partner Center product for %s", manifest.Identity.Name)
	}
	archive, err := os.CreateTemp("", "store-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	writer := zip.NewWriter(archive)
	for _, name := range packages {
		src, err := os.Open(filepath.Join("dist", name))
		if err != nil {
			return err
		}
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(entry, src)
		}
		if err := errors.Join(err, src.Close()); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	size, err := archive.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	path := "applications/" + product + "/submissions"
	var draft map[string]any
	if err := api("POST", path, nil, &draft); err != nil {
		return err
	}
	id, _ := draft["id"].(string)
	if id == "" {
		return errors.New("missing Microsoft submission ID")
	}
	path += "/" + id
	fmt.Printf("Microsoft Store | product=%s | submission=%s | version=%s\n", product, id, version)
	upload, _ := draft["fileUploadUrl"].(string)
	blob, err := url.Parse(upload)
	if err != nil || blob.Scheme != "https" || !strings.HasSuffix(blob.Hostname(), ".blob.core.windows.net") {
		return errors.New("invalid Microsoft submission upload URL")
	}
	items, ok := draft["applicationPackages"].([]any)
	if !ok {
		return fmt.Errorf("submission %s: missing applicationPackages", id)
	}
	for _, item := range items {
		pkg, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("submission %s: invalid package data", id)
		}
		arch, _ := pkg["architecture"].(string)
		for _, name := range packages {
			if arch != "" && strings.HasSuffix(name, "_"+strings.ToLower(arch)+".msix") {
				pkg["fileStatus"] = "PendingDelete"
			}
		}
	}
	for _, name := range packages {
		items = append(items, map[string]string{"fileName": name, "fileStatus": "PendingUpload"})
	}
	draft["applicationPackages"] = items
	draft["targetPublishMode"] = "Immediate"
	if err := api("PUT", path, draft, nil); err != nil {
		return err
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodPut, upload, io.NopCloser(archive))
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	req.Header.Set("Content-Type", "application/zip")
	if err := storeResponse(req, nil); err != nil {
		return err
	}
	if err := api("POST", path+"/commit", nil, nil); err != nil {
		return err
	}
	fmt.Println("Microsoft Store | submitted for certification |", id)
	for {
		var state struct {
			Status        string
			StatusDetails json.RawMessage
		}
		if err := api("GET", path+"/status", nil, &state); err != nil {
			return err
		}
		fmt.Printf("Microsoft Store | submission=%s | status=%s\n", id, state.Status)
		switch state.Status {
		case "CommitStarted", "PendingCommit":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
			}
		case "PreProcessing", "Certification", "Publishing", "Published", "Release", "PendingPublication":
			return nil
		default:
			return fmt.Errorf("submission %s: %s %s", id, state.Status, state.StatusDetails)
		}
	}
}

func verify(ctx context.Context, token string) (int, error) {
	var user struct {
		Account     struct{ ID, Username string }
		Permissions []string
	}
	status, err := storeRequest(ctx, "/whoami", nil, token, &user)
	if err == nil {
		if user.Account.ID == "" {
			return status, errors.New("missing Snap Store account ID")
		}
		if !slices.Contains(user.Permissions, "package_release") {
			return status, missingReleasePermission
		}
		fmt.Println("Authenticated |", user.Account.Username)
	}
	return status, err
}

func storeRequest(ctx context.Context, endpoint string, body any, credential string, result any) (int, error) {
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		method, reader = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+service+"/api/v2/tokens"+endpoint, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	switch endpoint {
	case "/exchange":
		req.Header.Set("Macaroons", credential)
	case "/whoami":
		req.Header.Set("Authorization", "Macaroon "+credential)
	}
	client := http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		message, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
		return resp.StatusCode, errors.Join(fmt.Errorf("%s %s: %s\n%s", method, req.URL.Path, resp.Status, message), err)
	}
	return resp.StatusCode, json.NewDecoder(resp.Body).Decode(result)
}

type uploadProgress struct {
	file *os.File
	size, sent int64
	percent int64
	start time.Time
}

func (p *uploadProgress) Read(buf []byte) (int, error) {
	n, err := p.file.Read(buf)
	p.sent += int64(n)
	percent := 100 * p.sent / p.size
	if percent > p.percent {
		p.percent = percent
		fmt.Printf("Upload | %d%% | %.1f / %.1f MiB | elapsed=%s\n", percent, float64(p.sent)/1048576, float64(p.size)/1048576, time.Since(p.start).Round(time.Second))
	}
	return n, err
}

func snapRequest(req *http.Request, token string, result any) error {
	if token != "" {
		if req.URL.Scheme != "https" || req.URL.Host != service || req.URL.User != nil {
			return errors.New("invalid Snap Store status URL")
		}
		req.Header.Set("Authorization", "Macaroon "+token)
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 45 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s\n%s", req.Method, req.URL.Path, resp.Status, data)
	}
	return json.Unmarshal(data, result)
}

func uploadSnap(name, path, token string) error {
	start := time.Now()
	defer func() { fmt.Println("Publish elapsed |", time.Since(start).Round(time.Second)) }()
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("invalid Snap file %s", path)
	}
	// Buffer only the multipart framing. Stream the file with a known Content-Length.
	var framing bytes.Buffer
	writer := multipart.NewWriter(&framing)
	if _, err := writer.CreateFormFile("binary", filepath.Base(path)); err != nil {
		return err
	}
	offset := framing.Len()
	if err := writer.Close(); err != nil {
		return err
	}
	progress := &uploadProgress{file: file, size: info.Size(), start: start}
	body := io.MultiReader(bytes.NewReader(framing.Bytes()[:offset]), progress, bytes.NewReader(framing.Bytes()[offset:]))
	req, err := http.NewRequest("POST", "https://storage.snapcraftcontent.com/unscanned-upload/", body)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size() + int64(framing.Len())
	req.Header.Set("Content-Type", writer.FormDataContentType())
	var storage struct {
		Successful bool
		ID string `json:"upload_id"`
		Error string `json:"error"`
	}
	fmt.Println("Upload | 0% |", path)
	if err := snapRequest(req, "", &storage); err != nil {
		return err
	}
	if !storage.Successful || storage.ID == "" {
		return fmt.Errorf("storage rejected upload: %s", storage.Error)
	}
	fmt.Println("File received | requesting automatic release to", releaseChannel)
	data, err := json.Marshal(map[string]any{
		"name":          name,
		"updown_id":     storage.ID,
		"channels":      []string{releaseChannel},
		"only_if_newer": true,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	push, err := http.NewRequestWithContext(ctx, "POST", "https://"+service+"/dev/api/snap-push/", bytes.NewReader(data))
	if err != nil {
		return err
	}
	push.Header.Set("Content-Type", "application/json")
	var submission struct {
		Success bool
		StatusURL string `json:"status_details_url"`
	}
	if err := snapRequest(push, token, &submission); err != nil {
		return err
	}
	if !submission.Success {
		return errors.New("missing Snap Store submission confirmation")
	}
	if submission.StatusURL == "" {
		return errors.New("Snap Store accepted the submission without a status_details_url")
	}
	fmt.Println("Submitted for review |", submission.StatusURL)
	receipt, err := os.CreateTemp(".", ".snap-status-"+name+"-*.json")
	if err != nil {
		return err
	}
	record := map[string]string{"package": path, "status_details_url": submission.StatusURL}
	if err := errors.Join(json.NewEncoder(receipt).Encode(record), receipt.Close()); err != nil {
		return err
	}
	fmt.Println("Submission saved |", receipt.Name())
	return waitForReview(submission.StatusURL, token)
}

func waitForReview(statusURL, token string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	lastCode := ""
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
		if err != nil {
			return err
		}
		var status struct {
			Processed bool
			CanRelease bool `json:"can_release"`
			Code string
			Revision int
			Errors []struct{ Code, Message string }
		}
		if err := snapRequest(req, token, &status); err != nil {
			return err
		}
		if status.Code != lastCode {
			fmt.Println("Snap Store |", status.Code)
			lastCode = status.Code
		}
		if status.Code == "processing_error" || len(status.Errors) > 0 {
			messages := []string{status.Code}
			for _, issue := range status.Errors {
				messages = append(messages, issue.Code, issue.Message)
			}
			return errors.New(strings.Join(messages, "\n"))
		}
		if status.Code == "need_manual_review" {
			fmt.Println("Awaiting manual review | automatic release requested for", releaseChannel, "|", statusURL)
			return nil
		}
		if status.Processed {
			if !status.CanRelease || status.Revision <= 0 {
				return fmt.Errorf("Snap Store | code=%s can_release=%t revision=%d", status.Code, status.CanRelease, status.Revision)
			}
			fmt.Println("Review passed | revision", status.Revision, "| automatic release requested for", releaseChannel)
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Snap Store status | %s | %w", statusURL, ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}
