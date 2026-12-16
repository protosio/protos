package scaleway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/protosio/protos/internal/hostinit"
	"github.com/protosio/protos/internal/provisioners"
	block "github.com/scaleway/scaleway-sdk-go/api/block/v1"
	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
)

const (
	testScalewayZone     = "fr-par-1"
	testScalewayVolumeID = "volume-id"
	testScalewayServerID = "server-id"
)

func TestScalewayInitUserDataIsTypedJSON(t *testing.T) {
	raw, err := scalewayInitUserData("  scw-origin-pub-key  ")
	if err != nil {
		t.Fatalf("scalewayInitUserData: %v", err)
	}
	meta, err := hostinit.ParseTypedUserData([]byte(raw))
	if err != nil {
		t.Fatalf("hostinit.ParseTypedUserData: %v", err)
	}
	if meta.InitOriginPublicKey != "scw-origin-pub-key" {
		t.Fatalf("parsed InitOriginPublicKey = %q, want scw-origin-pub-key", meta.InitOriginPublicKey)
	}
}

func TestConvertRawToSparseQCOW2(t *testing.T) {
	dir := t.TempDir()
	rawPath := filepath.Join(dir, "disk.raw")
	const diskSize = 64 * 1024 * 1024 // 64 MiB sparse raw image

	f, err := os.Create(rawPath)
	if err != nil {
		t.Fatalf("create raw: %v", err)
	}
	if err := f.Truncate(diskSize); err != nil {
		f.Close()
		t.Fatalf("truncate raw: %v", err)
	}
	// Write deterministic non-zero payloads across multiple clusters (including last cluster).
	patterns := []struct {
		offset int64
		data   []byte
	}{
		{0, bytes.Repeat([]byte{0x55, 0xAA, 0x13, 0x37}, 1024)},
		{17*qcow2ClusterSize + 123, []byte("protos-scaleway-qcow2-cluster-17")},
		{diskSize - 4096, bytes.Repeat([]byte{0xDE, 0xAD, 0xBE, 0xEF}, 1024)},
	}
	for _, p := range patterns {
		if _, err := f.WriteAt(p.data, p.offset); err != nil {
			f.Close()
			t.Fatalf("write raw at %d: %v", p.offset, err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	prepared, err := prepareQCOW2ForUpload(rawPath)
	if err != nil {
		t.Fatalf("prepareQCOW2ForUpload(raw) error = %v", err)
	}
	defer prepared.Cleanup()

	if prepared.VirtualSize != diskSize {
		t.Fatalf("VirtualSize = %d, want %d", prepared.VirtualSize, diskSize)
	}
	if prepared.FileSize >= 1024*1024 {
		t.Fatalf("expected sparse QCOW2 < 1 MiB for 3 allocated clusters, got %d bytes", prepared.FileSize)
	}

	hdr, err := os.ReadFile(prepared.Path)
	if err != nil {
		t.Fatalf("read generated qcow2: %v", err)
	}
	if got := binary.BigEndian.Uint32(hdr[0:4]); got != qcow2Magic {
		t.Fatalf("qcow2 magic = 0x%x, want 0x%x", got, qcow2Magic)
	}
	if got := binary.BigEndian.Uint32(hdr[4:8]); got != qcow2Version {
		t.Fatalf("qcow2 version = %d, want %d", got, qcow2Version)
	}

	// Re-running on an existing QCOW2 must pass through without re-encoding.
	passthrough, err := prepareQCOW2ForUpload(prepared.Path)
	if err != nil {
		t.Fatalf("prepareQCOW2ForUpload(qcow2) error = %v", err)
	}
	defer passthrough.Cleanup()
	if passthrough.Path != prepared.Path || passthrough.SHA256Hex != prepared.SHA256Hex || passthrough.VirtualSize != diskSize {
		t.Fatalf("expected passthrough QCOW2 match, got %+v vs %+v", passthrough, prepared)
	}

	// If qemu-img is installed locally, cross-verify format integrity & bit-exact content.
	if qemuImg, err := exec.LookPath("qemu-img"); err == nil {
		if out, err := exec.Command(qemuImg, "check", prepared.Path).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img check failed: %v\n%s", err, string(out))
		}
		if out, err := exec.Command(qemuImg, "compare", "-f", "raw", "-F", "qcow2", rawPath, prepared.Path).CombinedOutput(); err != nil {
			t.Fatalf("qemu-img compare failed: %v\n%s", err, string(out))
		}
	}
}

func TestUploadLocalImageNativeSBSFlow(t *testing.T) {
	dir := t.TempDir()
	rawPath := filepath.Join(dir, "protos-test.raw")
	if err := os.WriteFile(rawPath, bytes.Repeat([]byte("PROTOS-UEFI-DISK"), 8192), 0600); err != nil {
		t.Fatalf("write raw image: %v", err)
	}

	const (
		projectID  = "34198c6f-7468-429c-af4d-ea965ac7a2f7"
		snapshotID = "snap-sbs-1234"
		imageID    = "img-scw-5678"
	)

	var (
		mu             sync.Mutex
		s3Events       []string
		apiEvents      []string
		uploadedObject []byte
		createdImgName string
		bucketExists   bool
		progressCalls  atomic.Int64
	)

	s3Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=SCWACCESSKEY/") {
			t.Errorf("missing/invalid AWS4 Authorization header: %q", auth)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Header.Get("X-Amz-Date") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
			t.Errorf("missing required SigV4 headers")
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		trimmed := strings.TrimPrefix(r.URL.Path, "/")
		parts := strings.SplitN(trimmed, "/", 2)

		var putBody []byte
		if r.Method == http.MethodPut && len(parts) == 2 {
			var err error
			putBody, err = io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read S3 PUT body: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}

		mu.Lock()
		defer mu.Unlock()
		s3Events = append(s3Events, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodHead && len(parts) == 1:
			if bucketExists {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case r.Method == http.MethodPut && len(parts) == 1:
			bucketExists = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && len(parts) == 2:
			sum := sha256.Sum256(putBody)
			if gotHash := r.Header.Get("X-Amz-Content-Sha256"); gotHash != hex.EncodeToString(sum[:]) {
				t.Errorf("X-Amz-Content-Sha256 = %q, want %q", gotHash, hex.EncodeToString(sum[:]))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(putBody) < 4 || binary.BigEndian.Uint32(putBody[0:4]) != qcow2Magic {
				t.Errorf("uploaded S3 object does not start with QCOW2 magic")
			}
			uploadedObject = putBody
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && len(parts) == 2:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s3Server.Close)

	scwHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		apiEvents = append(apiEvents, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/block/v1/zones/fr-par-1/snapshots/import-from-object-storage":
			var req struct {
				Bucket    string `json:"bucket"`
				Key       string `json:"key"`
				Name      string `json:"name"`
				ProjectID string `json:"project_id"`
				Size      uint64 `json:"size"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode import snapshot req: %v", err)
			}
			if req.ProjectID != projectID || req.Size != uint64(scalewayMinSnapshotSize) || !strings.HasSuffix(req.Key, ".qcow2") {
				t.Errorf("unexpected import snapshot payload: %+v", req)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         snapshotID,
				"name":       req.Name,
				"status":     block.SnapshotStatusCreating,
				"project_id": projectID,
				"zone":       testScalewayZone,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/block/v1/zones/fr-par-1/snapshots/"+snapshotID:
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         snapshotID,
				"status":     block.SnapshotStatusAvailable,
				"project_id": projectID,
				"zone":       testScalewayZone,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/instance/v1/zones/fr-par-1/images":
			var req struct {
				Name       string `json:"name"`
				Arch       string `json:"arch"`
				RootVolume string `json:"root_volume"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode create image req: %v", err)
			}
			if req.Arch != "x86_64" || req.RootVolume != snapshotID {
				t.Errorf("unexpected create image payload: %+v", req)
			}
			createdImgName = req.Name
			writeJSON(w, http.StatusOK, map[string]any{
				"image": map[string]any{
					"id":          imageID,
					"name":        req.Name,
					"arch":        req.Arch,
					"state":       instance.ImageStateAvailable,
					"root_volume": map[string]any{"id": snapshotID, "volume_type": "sbs_snapshot"},
					"zone":        testScalewayZone,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/instance/v1/zones/fr-par-1/images":
			writeJSON(w, http.StatusOK, map[string]any{
				"images": []map[string]any{{
					"id":          imageID,
					"name":        createdImgName,
					"arch":        "x86_64",
					"state":       instance.ImageStateAvailable,
					"root_volume": map[string]any{"id": snapshotID, "volume_type": "sbs_snapshot"},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/instance/v1/zones/nl-ams-1/images":
			writeJSON(w, http.StatusOK, map[string]any{"images": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/instance/v1/zones/fr-par-1/images/"+imageID:
			writeJSON(w, http.StatusOK, map[string]any{
				"image": map[string]any{
					"id":          imageID,
					"name":        createdImgName,
					"root_volume": map[string]any{"id": snapshotID, "volume_type": "sbs_snapshot"},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/instance/v1/zones/fr-par-1/images/"+imageID:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/block/v1/zones/fr-par-1/snapshots/"+snapshotID:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Scaleway API request: %s %s", r.Method, r.URL.Path)
			writeScalewayNotFound(w, "test_route", r.URL.Path)
		}
	})

	sw := newTestScaleway(t, scwHandler)
	sw.credentials = &scalewayCredentials{
		organisationID: projectID,
		projectID:      projectID,
		accessKey:      "SCWACCESSKEY",
		secretKey:      "scw-secret-key",
	}
	sw.s3Client = newScalewayS3Client(sw.credentials.accessKey, sw.credentials.secretKey, s3Server.Client(), s3Server.URL)

	gotID, err := sw.UploadLocalImage(context.Background(), rawPath, "0.1.0", testScalewayZone, 2*time.Minute, func(p provisioners.UploadProgress) error {
		progressCalls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("UploadLocalImage() error = %v", err)
	}
	if gotID != imageID {
		t.Fatalf("UploadLocalImage() id = %q, want %q", gotID, imageID)
	}
	if len(uploadedObject) == 0 {
		t.Fatalf("expected QCOW2 bytes to be uploaded to S3")
	}
	if progressCalls.Load() == 0 {
		t.Fatalf("expected upload progress callback to be invoked")
	}
	if len(s3Events) != 4 || !strings.HasPrefix(s3Events[0], "HEAD ") || !strings.HasPrefix(s3Events[1], "PUT ") || !strings.HasPrefix(s3Events[2], "PUT ") || !strings.HasPrefix(s3Events[3], "DELETE ") {
		t.Fatalf("unexpected S3 event sequence: %#v", s3Events)
	}

	if err := sw.RemoveImage(imageID, testScalewayZone); err != nil {
		t.Fatalf("RemoveImage() error = %v", err)
	}
	wantAPIPrefix := []string{
		"POST /block/v1/zones/fr-par-1/snapshots/import-from-object-storage",
		"GET /block/v1/zones/fr-par-1/snapshots/" + snapshotID,
		"POST /instance/v1/zones/fr-par-1/images",
	}
	if !reflect.DeepEqual(apiEvents[:3], wantAPIPrefix) {
		t.Fatalf("API upload sequence = %#v, want prefix %#v", apiEvents, wantAPIPrefix)
	}
	if apiEvents[len(apiEvents)-2] != "DELETE /instance/v1/zones/fr-par-1/images/"+imageID ||
		apiEvents[len(apiEvents)-1] != "DELETE /block/v1/zones/fr-par-1/snapshots/"+snapshotID {
		t.Fatalf("expected RemoveImage to delete image + block snapshot, got tail: %#v", apiEvents[len(apiEvents)-2:])
	}
}

func TestLiveScalewayNativeUploadAndRemove(t *testing.T) {
	if os.Getenv("PROTOS_SCALEWAY_LIVE_TEST") != "1" {
		t.Skip("set PROTOS_SCALEWAY_LIVE_TEST=1 to run live Scaleway native SBS upload/remove smoke test")
	}

	envPath := os.Getenv("PROTOS_SCALEWAY_ENV")
	if envPath == "" {
		envPath = "../../../.env-scaleway"
	}
	imgPath := os.Getenv("PROTOS_SCALEWAY_IMAGE")
	if imgPath == "" {
		imgPath = "../../../os/out/amd64/protos-0.1.0-amd64.raw"
	}
	zone := os.Getenv("PROTOS_SCALEWAY_ZONE")
	if zone == "" {
		zone = testScalewayZone
	}

	rawEnv, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read %s: %v", envPath, err)
	}
	envMap := map[string]string{}
	for _, line := range strings.Split(string(rawEnv), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			envMap[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}

	sw := &scaleway{
		credentials: &scalewayCredentials{
			organisationID: envMap["ORG_ID"],
			projectID:      envMap["PROJECT_ID"],
			accessKey:      envMap["ACCESS_KEY"],
			secretKey:      envMap["SECRET_KEY"],
		},
	}
	if err := sw.Init(); err != nil {
		t.Fatalf("Init() error = %v", err)
	}

	start := time.Now()
	var maxUploaded int64
	imgID, err := sw.UploadLocalImage(context.Background(), imgPath, "0.1.0-go-sbs", zone, 5*time.Minute, func(p provisioners.UploadProgress) error {
		if p.BytesTransferred > maxUploaded {
			maxUploaded = p.BytesTransferred
		}
		return nil
	})
	if err != nil {
		t.Fatalf("UploadLocalImage() error = %v", err)
	}
	t.Logf("UploadLocalImage succeeded in %s: imageID=%s uploaded=%d bytes", time.Since(start).Round(time.Millisecond), imgID, maxUploaded)

	if err := sw.RemoveImage(imgID, zone); err != nil {
		t.Fatalf("RemoveImage(%s) error = %v", imgID, err)
	}
	t.Logf("RemoveImage(%s) succeeded", imgID)
}

func TestDeleteVolumeAttachedBlockDetachesBeforeRetryingBlockDelete(t *testing.T) {
	var mu sync.Mutex
	requests := make([]string, 0, 8)
	blockDeletes := 0
	blockGets := 0

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodDelete && r.URL.Path == blockVolumePath():
			blockDeletes++
			if blockDeletes == 1 {
				writeScalewayError(w, http.StatusPreconditionFailed, "precondition_failed", "Can't delete this block volume, it is in_use status", "volume", testScalewayVolumeID)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == instanceVolumePath():
			t.Errorf("Instance API volume DELETE must not follow a non-not-found Block API error")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == instanceVolumePath():
			writeScalewayNotFound(w, "instance_volume", testScalewayVolumeID)
		case r.Method == http.MethodGet && r.URL.Path == blockVolumePath():
			blockGets++
			if blockGets == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"id":     testScalewayVolumeID,
					"status": block.VolumeStatusInUse,
					"zone":   testScalewayZone,
					"references": []map[string]any{{
						"product_resource_type": "instance_server",
						"product_resource_id":   testScalewayServerID,
						"status":                block.ReferenceStatusAttached,
					}},
				})
				return
			}
			if blockGets == 2 {
				writeJSON(w, http.StatusOK, map[string]any{
					"id":         testScalewayVolumeID,
					"status":     block.VolumeStatusAvailable,
					"zone":       testScalewayZone,
					"references": []any{},
				})
				return
			}
			writeScalewayNotFound(w, "volume", testScalewayVolumeID)
		case r.Method == http.MethodPost && r.URL.Path == detachVolumePath():
			writeJSON(w, http.StatusOK, map[string]any{
				"server": map[string]any{"id": testScalewayServerID, "volumes": map[string]any{}},
			})
		default:
			t.Errorf("unexpected Scaleway request: %s %s", r.Method, r.URL.Path)
			writeScalewayNotFound(w, "test_route", r.URL.Path)
		}
	})

	sw := newTestScaleway(t, handler)
	if err := sw.DeleteVolume(testScalewayVolumeID, testScalewayZone); err != nil {
		t.Fatalf("DeleteVolume() error = %v", err)
	}

	want := []string{
		"DELETE " + blockVolumePath(),
		"GET " + blockVolumePath(),
		"POST " + detachVolumePath(),
		"GET " + instanceVolumePath(),
		"GET " + blockVolumePath(),
		"DELETE " + blockVolumePath(),
		"GET " + blockVolumePath(),
		"GET " + instanceVolumePath(),
	}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("Scaleway request sequence = %#v, want %#v", requests, want)
	}
}

func TestDeleteVolumeUsesInstanceAPIFallback(t *testing.T) {
	var mu sync.Mutex
	requests := make([]string, 0, 10)
	instanceDeletes := 0
	instanceGets := 0

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodDelete && r.URL.Path == blockVolumePath():
			writeScalewayNotFound(w, "volume", testScalewayVolumeID)
		case r.Method == http.MethodDelete && r.URL.Path == instanceVolumePath():
			instanceDeletes++
			if instanceDeletes == 1 {
				writeScalewayError(w, http.StatusPreconditionFailed, "precondition_failed", "resource is still in use, a server is attached to this volume", "instance_volume", testScalewayVolumeID)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == instanceVolumePath():
			instanceGets++
			if instanceGets == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"volume": map[string]any{
						"id":          testScalewayVolumeID,
						"volume_type": instance.VolumeVolumeTypeLSSD,
						"state":       instance.VolumeStateAvailable,
						"server":      map[string]any{"id": testScalewayServerID},
						"zone":        testScalewayZone,
					},
				})
				return
			}
			if instanceGets == 2 {
				writeJSON(w, http.StatusOK, map[string]any{
					"volume": map[string]any{
						"id":          testScalewayVolumeID,
						"volume_type": instance.VolumeVolumeTypeLSSD,
						"state":       instance.VolumeStateAvailable,
						"zone":        testScalewayZone,
					},
				})
				return
			}
			writeScalewayNotFound(w, "instance_volume", testScalewayVolumeID)
		case r.Method == http.MethodGet && r.URL.Path == blockVolumePath():
			writeScalewayNotFound(w, "volume", testScalewayVolumeID)
		case r.Method == http.MethodPost && r.URL.Path == detachVolumePath():
			writeJSON(w, http.StatusOK, map[string]any{
				"server": map[string]any{"id": testScalewayServerID, "volumes": map[string]any{}},
			})
		default:
			t.Errorf("unexpected Scaleway request: %s %s", r.Method, r.URL.Path)
			writeScalewayNotFound(w, "test_route", r.URL.Path)
		}
	})

	sw := newTestScaleway(t, handler)
	if err := sw.DeleteVolume(testScalewayVolumeID, testScalewayZone); err != nil {
		t.Fatalf("DeleteVolume() error = %v", err)
	}

	want := []string{
		"DELETE " + blockVolumePath(),
		"DELETE " + instanceVolumePath(),
		"GET " + blockVolumePath(),
		"GET " + instanceVolumePath(),
		"POST " + detachVolumePath(),
		"GET " + instanceVolumePath(),
		"DELETE " + blockVolumePath(),
		"DELETE " + instanceVolumePath(),
		"GET " + blockVolumePath(),
		"GET " + instanceVolumePath(),
	}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("Scaleway request sequence = %#v, want %#v", requests, want)
	}
}

func TestVolumeDeletedRequiresAbsenceFromBothScalewayAPIs(t *testing.T) {
	tests := []struct {
		name           string
		blockExists    bool
		instanceExists bool
		wantDeleted    bool
	}{
		{name: "block volume remains", blockExists: true},
		{name: "Instance API volume remains", instanceExists: true},
		{name: "both APIs report absent", wantDeleted: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == blockVolumePath():
					if test.blockExists {
						writeJSON(w, http.StatusOK, map[string]any{
							"id":     testScalewayVolumeID,
							"status": block.VolumeStatusAvailable,
							"zone":   testScalewayZone,
						})
						return
					}
					writeScalewayNotFound(w, "volume", testScalewayVolumeID)
				case r.Method == http.MethodGet && r.URL.Path == instanceVolumePath():
					if test.instanceExists {
						writeJSON(w, http.StatusOK, map[string]any{
							"volume": map[string]any{
								"id":          testScalewayVolumeID,
								"volume_type": instance.VolumeVolumeTypeLSSD,
								"state":       instance.VolumeStateAvailable,
								"zone":        testScalewayZone,
							},
						})
						return
					}
					writeScalewayNotFound(w, "instance_volume", testScalewayVolumeID)
				default:
					t.Errorf("unexpected Scaleway request: %s %s", r.Method, r.URL.Path)
					writeScalewayNotFound(w, "test_route", r.URL.Path)
				}
			})

			sw := newTestScaleway(t, handler)
			deleted, err := sw.volumeDeleted(testScalewayVolumeID, testScalewayZone)
			if err != nil {
				t.Fatalf("volumeDeleted() error = %v", err)
			}
			if deleted != test.wantDeleted {
				t.Fatalf("volumeDeleted() = %t, want %t", deleted, test.wantDeleted)
			}
		})
	}
}

func newTestScaleway(t *testing.T, handler http.Handler) *scaleway {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := scw.NewClient(
		scw.WithAPIURL(server.URL),
		scw.WithoutAuth(),
		scw.WithDefaultZone(scw.Zone(testScalewayZone)),
	)
	if err != nil {
		t.Fatalf("scw.NewClient() error = %v", err)
	}
	return &scaleway{
		client:      client,
		instanceAPI: instance.NewAPI(client),
		blockAPI:    block.NewAPI(client),
	}
}

func blockVolumePath() string {
	return fmt.Sprintf("/block/v1/zones/%s/volumes/%s", testScalewayZone, testScalewayVolumeID)
}

func instanceVolumePath() string {
	return fmt.Sprintf("/instance/v1/zones/%s/volumes/%s", testScalewayZone, testScalewayVolumeID)
}

func detachVolumePath() string {
	return fmt.Sprintf("/instance/v1/zones/%s/servers/%s/detach-volume", testScalewayZone, testScalewayServerID)
}

func writeScalewayNotFound(w http.ResponseWriter, resource string, resourceID string) {
	writeScalewayError(w, http.StatusNotFound, "not_found", "resource is not found", resource, resourceID)
}

func writeScalewayError(w http.ResponseWriter, status int, errorType string, message string, resource string, resourceID string) {
	writeJSON(w, status, map[string]any{
		"type":        errorType,
		"message":     message,
		"resource":    resource,
		"resource_id": resourceID,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("marshal test response: %v", err))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		panic(fmt.Sprintf("write test response: %v", err))
	}
}
