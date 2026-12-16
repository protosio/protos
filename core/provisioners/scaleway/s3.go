package scaleway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/protosio/protos/internal/provisioners"
)

const emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// scalewayS3Client is a minimal AWS SigV4 client for Scaleway Object Storage
// (s3.<region>.scw.cloud) used to stage QCOW2 images for Block Storage snapshot import.
type scalewayS3Client struct {
	accessKey  string
	secretKey  string
	httpClient *http.Client
	// endpointOverride, when set (primarily in tests), replaces https://s3.<region>.scw.cloud.
	endpointOverride string
}

func newScalewayS3Client(accessKey, secretKey string, httpClient *http.Client, endpointOverride string) *scalewayS3Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &scalewayS3Client{
		accessKey:        strings.TrimSpace(accessKey),
		secretKey:        strings.TrimSpace(secretKey),
		httpClient:       httpClient,
		endpointOverride: strings.TrimRight(strings.TrimSpace(endpointOverride), "/"),
	}
}

func scalewayStagingBucketName(projectID, region string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(projectID)))
	shortHash := hex.EncodeToString(sum[:6])
	cleanRegion := strings.ToLower(strings.TrimSpace(region))
	return fmt.Sprintf("protos-img-%s-%s", shortHash, cleanRegion)
}

func (c *scalewayS3Client) endpoint(region string) string {
	if c.endpointOverride != "" {
		return c.endpointOverride
	}
	return fmt.Sprintf("https://s3.%s.scw.cloud", strings.ToLower(strings.TrimSpace(region)))
}

func (c *scalewayS3Client) objectURL(region, bucket, key string) string {
	base := c.endpoint(region)
	escapedBucket := url.PathEscape(bucket)
	if key == "" {
		return base + "/" + escapedBucket
	}
	parts := strings.Split(strings.TrimLeft(key, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return base + "/" + escapedBucket + "/" + strings.Join(parts, "/")
}

func (c *scalewayS3Client) ensureBucket(ctx context.Context, region, bucket string) error {
	target := c.objectURL(region, bucket, "")
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return err
	}
	c.signRequest(req, region, emptyPayloadSHA256, time.Now().UTC())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("check Scaleway Object Storage bucket %q: %w", bucket, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("check Scaleway Object Storage bucket %q: unexpected HTTP %d", bucket, resp.StatusCode)
	}

	bodyBytes := []byte(fmt.Sprintf(
		`<CreateBucketConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><LocationConstraint>%s</LocationConstraint></CreateBucketConfiguration>`,
		region,
	))
	sum := sha256.Sum256(bodyBytes)
	payloadHash := hex.EncodeToString(sum[:])

	putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	putReq.ContentLength = int64(len(bodyBytes))
	putReq.Header.Set("Content-Type", "application/xml")
	c.signRequest(putReq, region, payloadHash, time.Now().UTC())

	putResp, err := c.httpClient.Do(putReq)
	if err != nil {
		return fmt.Errorf("create Scaleway Object Storage bucket %q: %w", bucket, err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(putResp.Body, 4096))
	putResp.Body.Close()
	if putResp.StatusCode == http.StatusOK || putResp.StatusCode == http.StatusCreated {
		return nil
	}
	if putResp.StatusCode == http.StatusConflict && strings.Contains(string(respBody), "BucketAlreadyOwnedByYou") {
		return nil
	}
	return fmt.Errorf("create Scaleway Object Storage bucket %q: HTTP %d: %s", bucket, putResp.StatusCode, strings.TrimSpace(string(respBody)))
}

func (c *scalewayS3Client) putObjectFile(ctx context.Context, region, bucket, key, filePath string, fileSize int64, payloadSHA256 string, progress provisioners.UploadProgressFunc) error {
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open qcow2 for S3 upload: %w", err)
	}
	defer f.Close()

	var body io.Reader = f
	if progress != nil {
		body = provisioners.NewUploadProgressReader(f, fileSize, "s3", progress)
	}

	target := c.objectURL(region, bucket, key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, body)
	if err != nil {
		return err
	}
	req.ContentLength = fileSize
	req.Header.Set("Content-Type", "application/octet-stream")
	c.signRequest(req, region, payloadSHA256, time.Now().UTC())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload qcow2 to Scaleway Object Storage %s/%s: %w", bucket, key, err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("upload qcow2 to Scaleway Object Storage %s/%s: HTTP %d: %s", bucket, key, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (c *scalewayS3Client) deleteObject(ctx context.Context, region, bucket, key string) error {
	target := c.objectURL(region, bucket, key)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, target, nil)
	if err != nil {
		return err
	}
	c.signRequest(req, region, emptyPayloadSHA256, time.Now().UTC())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("delete Scaleway Object Storage staging object %s/%s: %w", bucket, key, err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("delete Scaleway Object Storage staging object %s/%s: HTTP %d: %s", bucket, key, resp.StatusCode, strings.TrimSpace(string(respBody)))
}

func (c *scalewayS3Client) signRequest(req *http.Request, region, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	service := "s3"

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	req.Header.Set("Host", host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headers := map[string]string{
		"host":                 strings.TrimSpace(host),
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(headers[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQueryString(req.URL.Query()),
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	canonHash := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", dateStamp, region, service)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(canonHash[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+c.secretKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	kSigning := hmacSHA256(kService, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	authHeader := fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.accessKey, credentialScope, signedHeaders, signature,
	)
	req.Header.Set("Authorization", authHeader)
}

func canonicalQueryString(vals url.Values) string {
	if len(vals) == 0 {
		return ""
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), vals[k]...)
		sort.Strings(vs)
		ek := awsPercentEncode(k)
		for _, v := range vs {
			parts = append(parts, ek+"="+awsPercentEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

func awsPercentEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}
