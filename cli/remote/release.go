package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// ReleasesURL is where the Cinc projects' releases are. Tests replace it.
var ReleasesURL = "https://github.com/cinc-project"

// Package is a file of a release.
type Package struct {
	Version, File, URL, SHA256 string
}

// ErrNoPackage says that a release has no package for a host.
var ErrNoPackage = errors.New("no package")

var errNotFound = errors.New("not found")

var releaseTag = regexp.MustCompile(`^v[0-9][0-9A-Za-z.+-]*$`)

// FindPackage finds the package of project for a host, in version or, if that
// is empty, in the latest release.
func FindPackage(ctx context.Context, project, version string, host ServerFacts) (*Package, error) {
	base := ReleasesURL + "/" + project + "/releases"
	if version == "" {
		// It redirects to the release, which has its version in the address.
		final, _, err := fetchRelease(ctx, base+"/latest")
		if err != nil {
			return nil, fmt.Errorf("we couldn't find out the latest version of %s: %w", project, err)
		}
		version = path.Base(final)
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	if !releaseTag.MatchString(version) {
		return nil, fmt.Errorf("%q isn't a version of %s. They look like v1.2.3", version, project)
	}
	base += "/download/" + version + "/"
	_, sums, err := fetchRelease(ctx, base+"SHA256SUMS")
	if errors.Is(err, errNotFound) {
		return nil, fmt.Errorf("%s %s has %w to install", project, version, ErrNoPackage)
	} else if err != nil {
		return nil, fmt.Errorf("we couldn't get the checksums of %s %s: %w", project, version, err)
	}
	file := fmt.Sprintf("%s_%s_linux_%s.%s", project, version, host.Arch, host.Package)
	for line := range strings.Lines(sums) {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == file {
			return &Package{Version: version, File: file, URL: base + file, SHA256: f[0]}, nil
		}
	}
	return nil, fmt.Errorf("%s %s has %w for this kind of host (%s, %s)", project, version, ErrNoPackage, host.Arch, host.Package)
}

// fetchRelease returns the address that url ends up at, and what is there.
func fetchRelease(ctx context.Context, url string) (final, body string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return "", "", fmt.Errorf("%s: %w", url, errNotFound)
	} else if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("%s answered %s", url, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.Request.URL.String(), string(raw), err
}
