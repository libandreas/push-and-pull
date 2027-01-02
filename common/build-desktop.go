// Run from the project root on Windows or Linux with Go 1.27.1+:
// go run common/build-desktop.go
// From another directory use go -C <project-root> run ./common/build-desktop.go
// Optional -target: windows, windows-x64, windows-arm64, linux (amd64), or all.
// Windows metadata and icons come from desktop/AppxManifest.xml.
// Linux metadata and icons come from snap/snapcraft.yaml.in.
// Temporary build files live under the user's home. Finished files go to dist/.
// Go downloads the pinned build dependencies on first use.
// Snap builds share verified Ubuntu packages in the user's desktop-build cache.
//
// Install mksquashfs once on the computer that builds the Linux Snap.
// Windows: install MSYS2 from https://www.msys2.org/ and run in its terminal:
//   pacman -S --needed squashfs-tools
// Add the MSYS2 usr\bin directory (normally C:\msys64\usr\bin) to your user
// Path. Restart VS Code and open a new PowerShell terminal to check:
//   where.exe mksquashfs.exe
//   mksquashfs.exe -version
//
// Ubuntu or Debian: run in a terminal:
//   sudo apt update
//   sudo apt install squashfs-tools
//   command -v mksquashfs
//   mksquashfs -version
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"go.yaml.in/yaml/v3"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

func main() {
	start := time.Now()
	err := build()
	fmt.Println("Total elapsed |", time.Since(start).Round(time.Millisecond))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func nextVersion() (string, error) {
	const path = ".build-version.json"
	zone, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		return "", err
	}
	now := time.Now().In(zone)
	year, month := now.Year()%100, int(now.Month())
	state := map[string]int{}
	data, err := os.ReadFile(path)
	counter := 0
	if err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		for _, key := range []string{"year", "month", "counter"} {
			if value, ok := state[key]; !ok || value < 0 {
				return "", fmt.Errorf("invalid %s in %s", key, path)
			}
		}
		if state["year"] == year && state["month"] == month {
			if state["counter"] >= 65535 {
				return "", errors.New("monthly build counter exceeds the MSIX limit of 65535")
			}
			counter = state["counter"] + 1
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	data = fmt.Appendf(nil, "{\n  \"year\": %d,\n  \"month\": %d,\n  \"counter\": %d\n}\n", year, month, counter)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%d.%d", year, month, counter), nil
}

// snapStage records Unix permissions explicitly for packaging on Windows.
type snapStage struct {
	dir string
	args []string
}

func (stage *snapStage) addDirectory(name string) error {
	stage.args = append(stage.args, "-p", name+" m 0755 0 0")
	return os.Mkdir(filepath.Join(stage.dir, filepath.FromSlash(name)), 0755)
}

func (stage *snapStage) addFile(name string, data []byte, mode os.FileMode) error {
	stage.args = append(stage.args, "-p", fmt.Sprintf("%s m %04o 0 0", name, mode.Perm()))
	return os.WriteFile(filepath.Join(stage.dir, filepath.FromSlash(name)), data, mode)
}

func build() error {
	_, source, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(source) {
		return fmt.Errorf("cannot locate build-desktop.go from %q; run the builder without -trimpath", source)
	}
	root := filepath.Dir(filepath.Dir(source))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return err
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	fmt.Println("Build project |", root)
	target := flag.String("target", "all", "all, windows, windows-x64, windows-arm64 or linux")
	flag.Parse()
	if flag.NArg() != 0 || !slices.Contains([]string{"all", "windows", "windows-x64", "windows-arm64", "linux"}, *target) {
		return errors.New("usage: go run common/build-desktop.go [-target all|windows|windows-x64|windows-arm64|linux]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(home, ".ceres-build-")
	if err != nil {
		return err
	}
	defer func() {
		fmt.Println("Removing temporary files |", work)
		if err := os.RemoveAll(work); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	for _, key := range []string{"GOTMPDIR", "TMPDIR", "TMP", "TEMP"} {
		if err := os.Setenv(key, work); err != nil {
			return err
		}
	}
	version, err := nextVersion()
	if err != nil {
		return err
	}
	fmt.Printf("Build | version=%s | work=%s\n", version, work)
	var failures []error
	run := func(label string, task func() error) {
		start := time.Now()
		fmt.Println("Starting", label)
		if err := task(); err != nil {
			failure := fmt.Errorf("%s: %w", label, err)
			fmt.Fprintln(os.Stderr, failure)
			failures = append(failures, failure)
		}
		fmt.Printf("%s | elapsed=%s\n", label, time.Since(start).Round(time.Millisecond))
	}
	windowsArchitectures := []string{
		"x64",
		// Windows 11 on Arm emulates x64, so a native build may be optional.
		// Uncomment the next line to include ARM64 in all and windows builds.
		// "arm64",
	}
	if *target == "windows-arm64" {
		windowsArchitectures = []string{"arm64"}
	}
	for _, arch := range windowsArchitectures {
		if *target == "all" || *target == "windows" || *target == "windows-"+arch {
			run("Windows MSIX "+arch, func() error {
				return buildMSIX(work, version, arch)
			})
		}
	}
	if *target == "all" || *target == "linux" {
		run("Linux Snap amd64", func() error { return buildSnap(work, version) })
	}
	return errors.Join(failures...)
}

func compileDesktop(platform, arch, version, binary string) error {
	if err := os.MkdirAll(filepath.Dir(binary), 0755); err != nil {
		return err
	}
	flags := "-s -w -X main.buildVersion=" + version
	if platform == "windows" {
		flags += " -H=windowsgui"
	}
	fmt.Printf("[1/3] Building %s/%s | version=%s\n", platform, arch, version)
	cmd := exec.Command("go", "build", "-buildvcs=false", "-trimpath", "-ldflags", flags, "-o", binary, "./desktop")
	cmd.Env = append(os.Environ(), "GOOS="+platform, "GOARCH="+arch, "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	fmt.Println("Built", binary)
	return nil
}

type windowsManifest struct {
	Icon     string `xml:"urn:ceres-assistant:desktop-build icon,attr"`
	MenuIcon string `xml:"urn:ceres-assistant:desktop-build menuIcon,attr"`
	App      struct {
		ID         string `xml:"Id,attr"`
		Executable string `xml:"Executable,attr"`
	} `xml:"Applications>Application"`
}

func prepareManifest(version, arch string) (windowsManifest, []byte, error) {
	var manifest windowsManifest
	data, err := os.ReadFile("desktop/AppxManifest.xml")
	if err != nil {
		return manifest, nil, err
	}
	if err := xml.Unmarshal(data, &manifest); err != nil {
		return manifest, nil, err
	}
	if manifest.Icon == "" || manifest.App.ID == "" || !filepath.IsLocal(manifest.App.Executable) ||
		filepath.Base(manifest.App.Executable) != manifest.App.Executable {
		return manifest, nil, errors.New("invalid icon, Id or Executable in desktop/AppxManifest.xml")
	}
	if manifest.MenuIcon == "" {
		manifest.MenuIcon = manifest.Icon
	}
	// Preserve the original namespace prefixes and all project-specific extensions.
	identity := regexp.MustCompile(`<Identity\s[^>]*>`)
	tag := identity.Find(data)
	updated := tag
	for key, value := range map[string]string{"Version": version, "ProcessorArchitecture": arch} {
		attr := regexp.MustCompile(`\b` + key + `="[^"]*"`)
		if !attr.Match(updated) {
			return manifest, nil, fmt.Errorf("missing Identity.%s in desktop/AppxManifest.xml", key)
		}
		updated = attr.ReplaceAllLiteral(updated, []byte(key+"=\""+value+"\""))
	}
	data = bytes.Replace(data, tag, updated, 1)
	emptyTypes := regexp.MustCompile(`<uap:SupportedFileTypes\s*(?:/>|>\s*</uap:SupportedFileTypes>)`)
	if emptyTypes.Match(data) {
		source, err := os.ReadFile("www/text-file.js")
		if err != nil {
			return manifest, nil, err
		}
		table := regexp.MustCompile(`(?s)const types = \{(.*?)\};`).FindSubmatch(source)
		if table == nil {
			return manifest, nil, errors.New("missing document type map in www/text-file.js")
		}
		extensions := []string{"txt"}
		for _, match := range regexp.MustCompile(`\b([a-z0-9]+):\s*'`).FindAllSubmatch(table[1], -1) {
			extensions = append(extensions, string(match[1]))
		}
		slices.Sort(extensions)
		var types strings.Builder
		types.WriteString("<uap:SupportedFileTypes>")
		for _, ext := range slices.Compact(extensions) {
			fmt.Fprintf(&types, "<uap:FileType>.%s</uap:FileType>", ext)
		}
		types.WriteString("</uap:SupportedFileTypes>")
		data = emptyTypes.ReplaceAllLiteral(data, []byte(types.String()))
	}
	return manifest, data, nil
}

func buildMSIX(work, version, arch string) error {
	msixVersion := version + ".0"
	manifest, data, err := prepareManifest(msixVersion, arch)
	if err != nil {
		return err
	}
	app := manifest.App
	goArch, filename := "amd64", app.Executable
	if arch == "arm64" {
		goArch, filename = "arm64", app.ID+"_arm64.exe"
	}
	binary := filepath.Join("dist", "windows-amd64", filename)
	if err := compileDesktop("windows", goArch, version, binary); err != nil {
		return err
	}
	fmt.Println("[2/3] Preparing MSIX assets |", manifest.Icon, manifest.MenuIcon)
	assets := map[string][]byte{}
	images := map[string]image.Image{}
	for _, asset := range []struct {
		name, source string
		size         int
	}{
		{"StoreLogo", manifest.Icon, 50},
		{"Square44x44Logo", manifest.MenuIcon, 44},
		{"Square71x71Logo", manifest.MenuIcon, 71},
		{"Square150x150Logo", manifest.MenuIcon, 150},
		{"Square150x150Logo.scale-200", manifest.MenuIcon, 300},
	} {
		src := images[asset.source]
		if src == nil {
			raw, err := os.ReadFile(asset.source)
			if err != nil {
				return err
			}
			src, _, err = image.Decode(bytes.NewReader(raw))
			if err != nil {
				return fmt.Errorf("%s: %w", asset.source, err)
			}
			images[asset.source] = src
		}
		dst := image.NewRGBA(image.Rect(0, 0, asset.size, asset.size))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return err
		}
		assets["Assets/"+asset.name+".png"] = buf.Bytes()
	}
	fmt.Println("[3/3] Packing MSIX |", app.ID, msixVersion, arch)
	out, err := os.CreateTemp(work, "msix-*")
	if err != nil {
		return err
	}
	defer out.Close()
	archive := zip.NewWriter(out)
	var blocks bytes.Buffer
	blocks.WriteString(xml.Header + `<BlockMap xmlns="http://schemas.microsoft.com/appx/2010/blockmap" HashMethod="http://www.w3.org/2001/04/xmlenc#sha256">`)
	executable, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	if err := addPayload(archive, &blocks, app.Executable, executable); err != nil {
		return err
	}
	for name, content := range assets {
		if err := addPayload(archive, &blocks, name, content); err != nil {
			return err
		}
	}
	if err := addPayload(archive, &blocks, "AppxManifest.xml", data); err != nil {
		return err
	}
	blocks.WriteString("</BlockMap>")
	const types = xml.Header + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="exe" ContentType="application/octet-stream"/>
<Default Extension="png" ContentType="image/png"/>
<Override PartName="/AppxManifest.xml" ContentType="application/vnd.ms-appx.manifest+xml"/>
<Override PartName="/AppxBlockMap.xml" ContentType="application/vnd.ms-appx.blockmap+xml"/>
</Types>`
	for _, entry := range []struct {
		name string
		data []byte
	}{{"AppxBlockMap.xml", blocks.Bytes()}, {"[Content_Types].xml", []byte(types)}} {
		if err := addPayload(archive, nil, entry.name, entry.data); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	pkgName := strings.TrimSuffix(app.Executable, filepath.Ext(app.Executable))
	return publishPackage(out, pkgName, msixVersion, arch+".msix")
}

// Each MSIX block hashes 64 KiB of uncompressed data. Flush between blocks
// so their compressed sizes identify the exact boundaries in the ZIP stream.
func addPayload(archive *zip.Writer, blocks *bytes.Buffer, name string, data []byte) error {
	fmt.Printf("Packing %s | %d bytes\n", name, len(data))
	if blocks != nil {
		blocks.WriteString(`<File Name="`)
		if err := xml.EscapeText(blocks, []byte(strings.ReplaceAll(name, "/", "\\"))); err != nil {
			return err
		}
		fmt.Fprintf(blocks, `" Size="%d" LfhSize="%d">`, len(data), 30+len(name))
	}
	var compressed bytes.Buffer
	writer, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		return err
	}
	const size = 64 * 1024
	for offset := 0; offset < len(data); offset += size {
		end := min(offset+size, len(data))
		block := data[offset:end]
		before := compressed.Len()
		if _, err := writer.Write(block); err != nil {
			return err
		}
		if end == len(data) {
			err = writer.Close()
		} else {
			err = writer.Flush()
		}
		if err != nil {
			return err
		}
		if blocks != nil {
			hash := sha256.Sum256(block)
			fmt.Fprintf(blocks, `<Block Hash="%s" Size="%d"/>`, base64.StdEncoding.EncodeToString(hash[:]), compressed.Len()-before)
		}
		if end%(32<<20) == 0 {
			fmt.Printf("Packing %s | %d%%\n", name, 100*end/len(data))
		}
	}
	if blocks != nil {
		blocks.WriteString("</File>")
	}
	entry, err := archive.CreateRaw(&zip.FileHeader{
		Name: name, Method: zip.Deflate, ReaderVersion: 20, CreatorVersion: 20,
		CRC32: crc32.ChecksumIEEE(data), UncompressedSize64: uint64(len(data)),
		CompressedSize64: uint64(compressed.Len()), ModifiedDate: 33,
	})
	if err != nil {
		return err
	}
	_, err = compressed.WriteTo(entry)
	return err
}

// Ubuntu 24.04 amd64 payloads pinned to the SHA-256 values in the Ubuntu index.
// Only projects declaring stage-packages need these downloads.
type snapDependency struct {
	archive, digest, member, destination string
}

var snapDependencies = map[string][]snapDependency{
	"gstreamer1.0-nice": {
		{"universe/libn/libnice/gstreamer1.0-nice_0.1.21-2build3", "bb0db77e4e70372d3b0a9e1dd8c2bb7095ac765e5b3af3569fd7f73ec4f31065", "usr/lib/x86_64-linux-gnu/gstreamer-1.0/libgstnice.so", "lib/gstreamer-1.0/libgstnice.so"},
	},
	"gstreamer1.0-plugins-bad": {
		{"universe/g/gst-plugins-bad1.0/gstreamer1.0-plugins-bad_1.24.2-1ubuntu4", "56f47c2a6b390722416c962564da6ab5fc7315dcbaa653fe4457a8db6ed34ca6", "usr/lib/x86_64-linux-gnu/gstreamer-1.0/libgstwebrtc.so", "lib/gstreamer-1.0/libgstwebrtc.so"},
		{"universe/libs/libsrtp2/libsrtp2-1_2.5.0-3build1", "c2e7ee0ae64597f046fbfb197b8f36dfc9a5159b02d27e850f3a4d14a4603d77", "usr/lib/x86_64-linux-gnu/libsrtp2.so.1", "lib/libsrtp2.so.1"},
	},
	"xdotool": {
		{"universe/x/xdotool/xdotool_3.20160805.1-5build1", "58a202c74bce31ca2d72d4d514942a5ab6191932696adc5d21d909c9216b13cb", "usr/bin/xdotool", "bin/xdotool"},
		{"universe/x/xdotool/libxdo3_3.20160805.1-5build1", "3506c2824a74255439813f824a1629387452d52c6efd6d7916b8b54e458175e8", "usr/lib/x86_64-linux-gnu/libxdo.so.3", "lib/libxdo.so.3"},
		{"main/libx/libxinerama/libxinerama1_1.1.4-3build1", "c8c93a3efdbb06e314f41bf48af4ca3652e4a3826bab5b9e00887660e619f239", "usr/lib/x86_64-linux-gnu/libXinerama.so.1.0.0", "lib/libXinerama.so.1"},
		{"main/libx/libxtst/libxtst6_1.2.3-1.1ubuntu0.1", "2340688e034d5dd3f5ec180b1bed32407de16db1679ce85cec3e2d34625f50dd", "usr/lib/x86_64-linux-gnu/libXtst.so.6.1.0", "lib/libXtst.so.6"},
	},
}

func cacheDependency(filename string, data []byte) error {
	dir := filepath.Dir(filename)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "*.partial")
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close(), os.Remove(file.Name()))
	}
	if err := file.Close(); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	if err := os.Rename(file.Name(), filename); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	return nil
}

func loadDependency(url, digest string) ([]byte, error) {
	var filename string
	cache, err := os.UserCacheDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Snap cache | %s | %v\n", url, err)
	} else {
		filename = filepath.Join(cache, "desktop-build", "ubuntu", digest+".deb")
		data, err := os.ReadFile(filename)
		if err == nil {
			actual := fmt.Sprintf("%x", sha256.Sum256(data))
			if actual == digest {
				fmt.Println("Using cached package |", path.Base(url))
				return data, nil
			}
			fmt.Fprintf(os.Stderr, "Snap cache | %s | SHA-256 %s, expected %s\n", filename, actual, digest)
		} else if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "Snap cache | %s | %v\n", url, err)
		}
	}
	fmt.Println("Downloading", url)
	client := http.Client{Timeout: 90 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if actual := fmt.Sprintf("%x", sha256.Sum256(data)); actual != digest {
		return nil, fmt.Errorf("%s: SHA-256 %s, expected %s", url, actual, digest)
	}
	if filename != "" {
		if err := cacheDependency(filename, data); err != nil {
			fmt.Fprintf(os.Stderr, "Snap cache | %s | %v\n", url, err)
		}
	}
	return data, nil
}

func addDependency(image *snapStage, dep snapDependency) error {
	url := "https://archive.ubuntu.com/ubuntu/pool/" + dep.archive + "_amd64.deb"
	data, err := loadDependency(url, dep.digest)
	if err != nil {
		return err
	}
	// Debian packages are ar archives with a 60-byte header per member.
	if !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		return fmt.Errorf("invalid Debian archive: %s", url)
	}
	data = data[8:]
	for len(data) >= 60 {
		size, err := strconv.Atoi(strings.TrimSpace(string(data[48:58])))
		if err != nil || size < 0 || size > len(data)-60 {
			return fmt.Errorf("invalid ar member size in %s", url)
		}
		switch strings.TrimSpace(string(data[:16])) {
		case "data.tar.xz":
			reader, err := xz.NewReader(bytes.NewReader(data[60:60+size]))
			if err != nil {
				return err
			}
			return extractDependency(image, dep, tar.NewReader(reader))
		case "data.tar.zst":
			reader, err := zstd.NewReader(bytes.NewReader(data[60:60+size]))
			if err != nil {
				return err
			}
			defer reader.Close()
			return extractDependency(image, dep, tar.NewReader(reader))
		}
		data = data[60+size:]
		if size%2 != 0 && len(data) > 0 {
			data = data[1:]
		}
	}
	return fmt.Errorf("missing data.tar.zst in %s", url)
}

func extractDependency(image *snapStage, dep snapDependency, reader *tar.Reader) error {
	pkg, _, _ := strings.Cut(path.Base(dep.archive), "_")
	files := map[string]string{
		dep.member: dep.destination,
		"usr/share/doc/" + pkg + "/copyright": "licenses/" + pkg + ".txt",
	}
	if pkg == "gstreamer1.0-plugins-bad" {
		for _, plugin := range []string{"libgstdtls.so", "libgstsrtp.so", "libgstsctp.so"} {
			files[path.Join(path.Dir(dep.member), plugin)] = path.Join(path.Dir(dep.destination), plugin)
		}
	}
	for len(files) > 0 {
		header, err := reader.Next()
		if err != nil {
			return fmt.Errorf("%s: missing %v: %w", pkg, files, err)
		}
		name := path.Clean(header.Name)
		target, ok := files[name]
		if !ok || header.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		if err := image.addFile(target, data, header.FileInfo().Mode().Perm()); err != nil {
			return err
		}
		delete(files, name)
	}
	return nil
}

func buildSnap(work, version string) error {
	tool := "mksquashfs"
	if runtime.GOOS == "windows" {
		tool = "mksquashfs.exe"
	}
	packager, err := exec.LookPath(tool)
	if errors.Is(err, exec.ErrNotFound) {
		hint := "Install squashfs-tools and make sure mksquashfs is on PATH. On Ubuntu or Debian, run: sudo apt install squashfs-tools"
		if runtime.GOOS == "windows" {
			hint = `In the MSYS2 terminal, run: pacman -S --needed squashfs-tools. Add the MSYS2 usr\bin directory to your Path and restart VS Code or your terminal.`
		}
		return fmt.Errorf("command not found: %s\n%w\n%s", tool, err, hint)
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile("snap/snapcraft.yaml.in")
	if err != nil {
		return err
	}
	var source struct {
		Name, Title, Summary, Description, Base, Grade, Confinement, Icon string
		Apps map[string]struct {
			Command, Desktop, Autostart string
			Extensions, Plugs []string
			Environment map[string]string
		}
		Parts struct {
			Application struct {
				StagePackages []string `yaml:"stage-packages"`
			}
		}
	}
	if err := yaml.Unmarshal(data, &source); err != nil {
		return err
	}
	name := source.Name
	app := source.Apps[name]
	if !regexp.MustCompile("^[a-z0-9][a-z0-9-]*$").MatchString(name) || source.Base != "core24" ||
		len(app.Extensions) != 1 || app.Extensions[0] != "gnome" || app.Command != "bin/"+name {
		return errors.New("expected a core24 GNOME snap with command bin/<name>")
	}
	icon, err := os.ReadFile(source.Icon)
	if err != nil {
		return err
	}
	desktop, err := os.ReadFile(app.Desktop + ".in")
	if err != nil {
		return err
	}
	displayName := regexp.MustCompile(`(?m)^Name=([^\r\n]+)`).FindSubmatch(desktop)
	if displayName == nil {
		return fmt.Errorf("missing Name in %s.in", app.Desktop)
	}
	pkgName := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(string(displayName[1])), "-")
	pkgName = strings.Trim(pkgName, "-")
	if pkgName == "" {
		return fmt.Errorf("invalid package filename from Name in %s.in", app.Desktop)
	}
	binary := filepath.Join("dist", "linux-amd64", name)
	if err := compileDesktop("linux", "amd64", version, binary); err != nil {
		return err
	}
	fmt.Println("[2/3] Preparing Snap metadata")
	const platform = "$SNAP/gnome-platform/usr"
	const lib = platform + "/lib/x86_64-linux-gnu"
	const gpu = "$SNAP/gpu-2404/usr/lib/x86_64-linux-gnu"
	plugs := map[string]any{}
	for _, mount := range []struct{ name, target, provider string }{
		{"gnome-46-2404", "gnome-platform", "gnome-46-2404"},
		{"gpu-2404", "gpu-2404", "mesa-2404"},
		{"gtk-3-themes", "data-dir/themes", "gtk-common-themes"},
		{"icon-themes", "data-dir/icons", "gtk-common-themes"},
		{"sound-themes", "data-dir/sounds", "gtk-common-themes"},
	} {
		plugs[mount.name] = map[string]string{
			"interface": "content", "target": "$SNAP/" + mount.target, "default-provider": mount.provider,
		}
	}
	layout := map[string]any{}
	for _, dir := range []string{"webkitgtk-6.0", "webkit2gtk-4.1"} {
		layout["/usr/lib/x86_64-linux-gnu/"+dir] = map[string]string{"bind": lib + "/" + dir}
	}
	settings := map[string]any{
		"command": app.Command,
		"plugs": append(app.Plugs, "desktop", "desktop-legacy", "gsettings", "opengl", "wayland", "x11"),
	}
	if app.Autostart != "" {
		settings["autostart"] = app.Autostart
	}
	if len(app.Environment) > 0 {
		settings["environment"] = app.Environment
	}
	meta, err := yaml.Marshal(map[string]any{
		"name": name, "version": version, "title": source.Title, "summary": source.Summary,
		"description": source.Description, "base": source.Base, "grade": source.Grade,
		"confinement": source.Confinement, "architectures": []string{"amd64"},
		"apps": map[string]any{name: settings},
		"plugs": plugs, "layout": layout,
		"environment": map[string]string{
			"PATH": "$SNAP/bin:$PATH",
			"LD_LIBRARY_PATH": "$SNAP/lib:" + lib + ":" + lib + "/blas:" + lib + "/lapack:" + platform + "/lib:" + gpu + ":$LD_LIBRARY_PATH",
			"XDG_DATA_DIRS": "$SNAP/data-dir:" + platform + "/share:/usr/share",
			"XDG_CONFIG_DIRS": "$SNAP/gnome-platform/etc/xdg:/etc/xdg",
			"GIO_MODULE_DIR": lib + "/gio/modules",
			"GST_PLUGIN_PATH_1_0": "$SNAP/lib/gstreamer-1.0:" + lib + "/gstreamer-1.0",
			"GST_PLUGIN_SCANNER_1_0": lib + "/gstreamer1.0/gstreamer-1.0/gst-plugin-scanner",
			"LIBGL_DRIVERS_PATH": gpu + "/dri",
		},
	})
	if err != nil {
		return err
	}
	fmt.Println("[3/3] Packing SquashFS with XZ")
	executable, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	image := snapStage{
		dir: filepath.Join(work, "snap-root"),
		args: []string{".", "../packed.snap", "-noappend", "-comp", "xz", "-no-fragments", "-no-progress", "-all-root", "-no-xattrs", "-root-mode", "0755"},
	}
	if err := os.Mkdir(image.dir, 0755); err != nil {
		return err
	}
	for _, dir := range []string{"bin", "meta", "meta/gui", "gnome-platform", "gpu-2404", "data-dir", "data-dir/themes", "data-dir/icons", "data-dir/sounds"} {
		if err := image.addDirectory(dir); err != nil {
			return err
		}
	}
	for _, file := range []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{app.Command, executable, 0755},
		{"meta/snap.yaml", meta, 0644},
		{"meta/gui/icon.png", icon, 0644},
		{"meta/gui/" + name + ".desktop", desktop, 0644},
	} {
		if err := image.addFile(file.path, file.data, file.mode); err != nil {
			return err
		}
	}
	if len(source.Parts.Application.StagePackages) > 0 {
		for _, dir := range []string{"lib", "lib/gstreamer-1.0", "licenses"} {
			if err := image.addDirectory(dir); err != nil {
				return err
			}
		}
		var failures []error
		for _, pkg := range source.Parts.Application.StagePackages {
			deps, ok := snapDependencies[pkg]
			if !ok {
				failures = append(failures, fmt.Errorf("unsupported stage-package: %s", pkg))
				continue
			}
			for _, dep := range deps {
				if err := addDependency(&image, dep); err != nil {
					failures = append(failures, fmt.Errorf("%s: %w", dep.archive, err))
				}
			}
		}
		if len(failures) > 0 {
			return errors.Join(failures...)
		}
	}
	cmd := exec.Command(packager, image.args...)
	cmd.Dir = image.dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	out, err := os.Open(filepath.Join(work, "packed.snap"))
	if err != nil {
		return err
	}
	defer out.Close()
	return publishPackage(out, pkgName, version, "amd64.snap")
}

func publishPackage(out *os.File, name, version, suffix string) error {
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return err
	}
	target := filepath.Join("dist", name+"_"+version+"_"+suffix)
	fmt.Println("Copying package |", target)
	dest, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dest, out)
	if err := errors.Join(copyErr, dest.Close()); err != nil {
		return errors.Join(err, os.Remove(target))
	}
	if err := out.Close(); err != nil {
		return err
	}
	fmt.Println("Built", target)
	entries, err := os.ReadDir("dist")
	if err != nil {
		return err
	}
	current := strings.Split(version, ".")
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(name) + "_([0-9]+(?:\\.[0-9]+)*)_" + regexp.QuoteMeta(suffix) + "$")
	var cleanupErr error
	for _, entry := range entries {
		match := pattern.FindStringSubmatch(entry.Name())
		if !entry.Type().IsRegular() || match == nil {
			continue
		}
		parts := strings.Split(match[1], ".")
		if len(parts) != len(current) {
			continue
		}
		var old, latest [4]uint64
		valid := true
		for i, part := range parts {
			old[i], err = strconv.ParseUint(part, 10, 64)
			if err != nil {
				valid = false
				break
			}
			latest[i], _ = strconv.ParseUint(current[i], 10, 64)
		}
		if !valid {
			continue
		}
		for i := range current {
			if old[i] == latest[i] {
				continue
			}
			if old[i] < latest[i] {
				path := filepath.Join("dist", entry.Name())
				if err := os.Remove(path); err != nil {
					cleanupErr = errors.Join(cleanupErr, err)
				} else {
					fmt.Println("Removed previous build", path)
				}
			}
			break
		}
	}
	return cleanupErr
}
