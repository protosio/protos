package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	stdruntime "runtime"
	"strings"
	"time"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type parsedImageRef struct {
	Registry   string
	Repository string
	Reference  string // tag or sha256:... digest
}

func parseImageRef(ref string) (parsedImageRef, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return parsedImageRef{}, fmt.Errorf("image reference is empty")
	}

	var reference string
	namePart := ref
	if idx := strings.Index(ref, "@"); idx != -1 {
		namePart = ref[:idx]
		reference = ref[idx+1:]
	} else {
		lastSlash := strings.LastIndex(ref, "/")
		lastColon := strings.LastIndex(ref, ":")
		if lastColon > lastSlash {
			namePart = ref[:lastColon]
			reference = ref[lastColon+1:]
		} else {
			reference = "latest"
		}
	}

	parts := strings.SplitN(namePart, "/", 2)
	registry := "registry-1.docker.io"
	repo := namePart
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost") {
		registry = parts[0]
		repo = parts[1]
		if registry == "docker.io" || registry == "index.docker.io" {
			registry = "registry-1.docker.io"
		}
	} else if !strings.Contains(namePart, "/") {
		repo = "library/" + namePart
	}
	if repo == "" {
		return parsedImageRef{}, fmt.Errorf("invalid image reference %q", ref)
	}
	return parsedImageRef{
		Registry:   registry,
		Repository: repo,
		Reference:  reference,
	}, nil
}

// Pull fetches an OCI/Docker image from an OCI Distribution Spec v2 registry directly
// into ContentStore, verifying every fetched manifest, config, and layer digest.
func (cs *ContentStore) Pull(ctx context.Context, imageRef string) (ImageRecord, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	parsed, err := parseImageRef(imageRef)
	if err != nil {
		return ImageRecord{}, err
	}

	scheme := "https"
	if strings.HasPrefix(parsed.Registry, "127.0.0.1") || strings.HasPrefix(parsed.Registry, "localhost") || strings.HasPrefix(parsed.Registry, "[::1]") {
		scheme = "http"
	}
	baseURL := fmt.Sprintf("%s://%s/v2/%s", scheme, parsed.Registry, parsed.Repository)
	httpClient := &http.Client{Timeout: 5 * time.Minute}
	var bearerToken string

	doAuthed := func(reqURL string, accept string) (*http.Response, error) {
		for attempt := 0; attempt < 2; attempt++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
			if err != nil {
				return nil, err
			}
			if accept != "" {
				req.Header.Set("Accept", accept)
			}
			if bearerToken != "" {
				req.Header.Set("Authorization", "Bearer "+bearerToken)
			}
			resp, err := httpClient.Do(req)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
				wwwAuth := resp.Header.Get("WWW-Authenticate")
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				tok, tokErr := fetchRegistryBearerToken(ctx, httpClient, wwwAuth)
				if tokErr != nil {
					return nil, fmt.Errorf("registry auth for %s: %w", imageRef, tokErr)
				}
				bearerToken = tok
				continue
			}
			return resp, nil
		}
		return nil, fmt.Errorf("registry authorization failed for %s", imageRef)
	}

	acceptHeader := strings.Join([]string{
		ocispec.MediaTypeImageIndex,
		mediaTypeDockerManifestList,
		ocispec.MediaTypeImageManifest,
		mediaTypeDockerManifestV2,
	}, ", ")

	fetchManifest := func(ref string) (ocispec.Descriptor, []byte, error) {
		resp, err := doAuthed(baseURL+"/manifests/"+ref, acceptHeader)
		if err != nil {
			return ocispec.Descriptor{}, nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return ocispec.Descriptor{}, nil, fmt.Errorf("GET manifest %s: HTTP %d: %s", ref, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return ocispec.Descriptor{}, nil, err
		}
		dgst, err := cs.PutBlobBytes(raw)
		if err != nil {
			return ocispec.Descriptor{}, nil, err
		}
		if hdrDigest := strings.TrimSpace(resp.Header.Get("Docker-Content-Digest")); hdrDigest != "" {
			if want, err := digest.Parse(hdrDigest); err == nil && want != dgst {
				return ocispec.Descriptor{}, nil, fmt.Errorf("manifest digest mismatch: got %s, header %s", dgst, want)
			}
		}
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if ct == "" {
			ct = ocispec.MediaTypeImageManifest
		}
		return ocispec.Descriptor{
			MediaType: ct,
			Digest:    dgst,
			Size:      int64(len(raw)),
		}, raw, nil
	}

	targetDesc, targetRaw, err := fetchManifest(parsed.Reference)
	if err != nil {
		return ImageRecord{}, err
	}

	manifestDesc := targetDesc
	manifestRaw := targetRaw

	// If the registry returned a multi-arch index/manifest list, select linux/<GOARCH> (or wasi/wasm).
	if targetDesc.MediaType == ocispec.MediaTypeImageIndex || targetDesc.MediaType == mediaTypeDockerManifestList || isIndexJSON(targetRaw) {
		var idx ocispec.Index
		if err := json.Unmarshal(targetRaw, &idx); err != nil {
			return ImageRecord{}, fmt.Errorf("parse remote index %s: %w", imageRef, err)
		}
		var chosen *ocispec.Descriptor
		for i := range idx.Manifests {
			m := &idx.Manifests[i]
			if m.Platform != nil && ((m.Platform.OS == "linux" && m.Platform.Architecture == stdruntime.GOARCH) || m.Platform.OS == "wasi") {
				chosen = m
				break
			}
		}
		if chosen == nil {
			return ImageRecord{}, fmt.Errorf("image %s has no manifest for linux/%s", imageRef, stdruntime.GOARCH)
		}
		manifestDesc, manifestRaw, err = fetchManifest(chosen.Digest.String())
		if err != nil {
			return ImageRecord{}, err
		}
	}

	var mf ocispec.Manifest
	if err := json.Unmarshal(manifestRaw, &mf); err != nil {
		return ImageRecord{}, fmt.Errorf("parse remote manifest %s: %w", imageRef, err)
	}

	downloadBlob := func(desc ocispec.Descriptor) error {
		if desc.Digest == "" || cs.HasBlob(desc.Digest, desc.Size) {
			return nil
		}
		resp, err := doAuthed(baseURL+"/blobs/"+desc.Digest.String(), "")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return fmt.Errorf("GET blob %s: HTTP %d: %s", desc.Digest, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if _, _, err := cs.WriteBlob(resp.Body, desc.Digest, desc.Size); err != nil {
			return fmt.Errorf("write blob %s: %w", desc.Digest, err)
		}
		return nil
	}

	if err := downloadBlob(mf.Config); err != nil {
		return ImageRecord{}, fmt.Errorf("pull config blob: %w", err)
	}
	for _, layer := range mf.Layers {
		if err := downloadBlob(layer); err != nil {
			return ImageRecord{}, fmt.Errorf("pull layer blob %s: %w", layer.Digest, err)
		}
	}

	rec := ImageRecord{
		Ref:       imageRef,
		Target:    manifestDesc,
		CreatedAt: time.Now().UTC(),
	}
	resolved, err := cs.ResolveImage(rec, "linux", stdruntime.GOARCH)
	if err != nil {
		return ImageRecord{}, err
	}
	rec.Kind = resolved.Kind
	if resolved.WasmDigest != "" {
		rec.WasmDigest = resolved.WasmDigest.String()
	}
	if err := cs.PutImage(rec); err != nil {
		return ImageRecord{}, err
	}
	return rec, nil
}

func fetchRegistryBearerToken(ctx context.Context, client *http.Client, header string) (string, error) {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(header), "bearer ") {
		return "", fmt.Errorf("unsupported WWW-Authenticate challenge %q", header)
	}
	params := parseAuthParams(header[len("Bearer "):])
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("missing bearer realm in %q", header)
	}
	u, err := url.Parse(realm)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if svc := params["service"]; svc != "" {
		q.Set("service", svc)
	}
	if scope := params["scope"]; scope != "" {
		q.Set("scope", scope)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint %s returned HTTP %d", u.String(), resp.StatusCode)
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Token != "" {
		return payload.Token, nil
	}
	if payload.AccessToken != "" {
		return payload.AccessToken, nil
	}
	return "", fmt.Errorf("empty bearer token from %s", u.String())
}

func parseAuthParams(s string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return out
}
