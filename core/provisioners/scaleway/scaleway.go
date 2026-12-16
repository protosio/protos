package scaleway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/provisioners"
	"github.com/protosio/protos/internal/util"
	account "github.com/scaleway/scaleway-sdk-go/api/account/v3"
	block "github.com/scaleway/scaleway-sdk-go/api/block/v1"
	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
)

const (
	scalewayMinSnapshotSize = 10 * scw.GB

	scalewayAuthOrganisationID = "ORGANISATION_ID"
	scalewayAuthProjectID      = "PROJECT_ID"
	scalewayAuthAccessKey      = "ACCESS_KEY"
	scalewayAuthSecretKey      = "SECRET_KEY"
)

var scalewayAuthFields = []string{scalewayAuthOrganisationID, scalewayAuthAccessKey, scalewayAuthSecretKey}
var log = util.GetLogger("provisioner.scaleway")

const Type = provisioners.Type("scaleway")

type scalewayCredentials struct {
	organisationID string
	projectID      string
	accessKey      string
	secretKey      string
}

type scaleway struct {
	provisioners.ProvisionerMetadata

	sm                 *pcrypto.Manager
	credentials        *scalewayCredentials
	client             *scw.Client
	instanceAPI        *instance.API
	blockAPI           *block.API
	projectAPI         *account.ProjectAPI
	s3Client           *scalewayS3Client
	s3EndpointOverride string
}

func NewFactory() provisioners.ProvisionerFactory {
	return provisioners.NewTypedProvisionerFactory(Type, scalewayAuthFields, decodeScalewayCredentials, newScalewayClient)
}

func newScalewayClient(metadata provisioners.ProvisionerMetadata, deps provisioners.ProvisionerDeps, credentials scalewayCredentials) (provisioners.Provisioner, error) {
	if deps.SecretManager == nil {
		return nil, errors.New("secret manager is nil")
	}
	return &scaleway{
		ProvisionerMetadata: metadata,
		sm:                  deps.SecretManager,
		credentials:         &credentials,
	}, nil
}

func decodeScalewayCredentials(auth map[string]string) (scalewayCredentials, error) {
	if len(auth) == 0 {
		return scalewayCredentials{}, errors.New("Scaleway credentials are required")
	}

	credentials := scalewayCredentials{}
	for key, value := range auth {
		if strings.TrimSpace(value) == "" {
			return scalewayCredentials{}, errors.Errorf("Credentials field '%s' is empty", key)
		}
		switch key {
		case scalewayAuthOrganisationID:
			credentials.organisationID = value
		case scalewayAuthProjectID:
			credentials.projectID = value
		case scalewayAuthAccessKey:
			credentials.accessKey = value
		case scalewayAuthSecretKey:
			credentials.secretKey = value
		default:
			return scalewayCredentials{}, errors.Errorf("Credentials field '%s' not supported by Scaleway cloud provider", key)
		}
	}

	for _, requiredField := range scalewayAuthFields {
		if strings.TrimSpace(auth[requiredField]) == "" {
			return scalewayCredentials{}, errors.Errorf("Credentials field '%s' is required", requiredField)
		}
	}
	return credentials, nil
}

func transformStatus(status instance.ServerState) string {
	switch status {
	case instance.ServerStateRunning:
		return provisioners.ServerStateRunning
	case instance.ServerStateStopped:
		return provisioners.ServerStateStopped
	case instance.ServerStateStarting, instance.ServerStateStopping:
		return provisioners.ServerStateChanging
	default:
		return provisioners.ServerStateOther
	}
}

//
// Config methods
//

func (sw *scaleway) SupportedLocations() []string {
	return []string{string(scw.ZoneFrPar1), string(scw.ZoneNlAms1)}
}

func (sw *scaleway) Init() error {
	var err error
	clientOptions := []scw.ClientOption{
		scw.WithDefaultOrganizationID(sw.credentials.organisationID),
		scw.WithAuth(sw.credentials.accessKey, sw.credentials.secretKey),
	}
	if sw.credentials.projectID != "" {
		clientOptions = append(clientOptions, scw.WithDefaultProjectID(sw.credentials.projectID))
	}

	sw.client, err = scw.NewClient(clientOptions...)
	if err != nil {
		return errors.Wrap(err, "Failed to init Scaleway client")
	}

	sw.instanceAPI = instance.NewAPI(sw.client)
	sw.blockAPI = block.NewAPI(sw.client)
	sw.projectAPI = account.NewProjectAPI(sw.client)
	sw.credentials.projectID, err = sw.resolveProjectID()
	if err != nil {
		return err
	}
	sw.s3Client = newScalewayS3Client(sw.credentials.accessKey, sw.credentials.secretKey, nil, sw.s3EndpointOverride)
	return nil
}

func (sw *scaleway) resolveProjectID() (string, error) {
	if sw.credentials.projectID != "" {
		return sw.credentials.projectID, nil
	}
	if projectID, found := sw.client.GetDefaultProjectID(); found && projectID != "" {
		return projectID, nil
	}

	projects, err := sw.projectAPI.ListProjects(&account.ProjectAPIListProjectsRequest{OrganizationID: sw.credentials.organisationID}, scw.WithAllPages())
	if err != nil {
		if isScalewayPermissionsError(err) && sw.credentials.organisationID != "" {
			log.Debugf("Scaleway API key lacks project list permission; defaulting project ID to organization ID '%s'", sw.credentials.organisationID)
			return sw.credentials.organisationID, nil
		}
		return "", errors.Wrap(err, "Failed to retrieve Scaleway projects")
	}
	if len(projects.Projects) == 0 {
		return "", errors.Errorf("Scaleway organization '%s' has no projects", sw.credentials.organisationID)
	}
	return projects.Projects[0].ID, nil
}

func (sw *scaleway) SupportedMachines(location string) (map[string]provisioners.MachineSpec, error) {
	vms := map[string]provisioners.MachineSpec{}
	inst, err := sw.instanceAPI.ListServersTypes(&instance.ListServersTypesRequest{Zone: scw.Zone(location)}, scw.WithAllPages())
	if err != nil {
		return vms, errors.Wrap(err, "Failed to retrieve Scaleway instance types")
	}
	for id, srvType := range inst.Servers {
		if srvType == nil || srvType.Arch != "x86_64" {
			continue
		}
		if !isSupportedScalewayMachine(id) {
			continue
		}
		var defaultStorage uint32
		if srvType.VolumesConstraint != nil {
			defaultStorage = uint32(srvType.VolumesConstraint.MinSize / 1000000000)
		}
		var bandwidth uint32
		if srvType.Network != nil && srvType.Network.SumInternetBandwidth != nil {
			bandwidth = uint32(*srvType.Network.SumInternetBandwidth)
		}
		vms[id] = provisioners.MachineSpec{
			Cores:                srvType.Ncpus,
			Memory:               uint32(srvType.RAM / 1048576),
			DefaultStorage:       defaultStorage,
			Baremetal:            false,
			Bandwidth:            bandwidth,
			IncludedDataTransfer: 0,
			PriceMonthly:         srvType.HourlyPrice * 24 * 30,
		}
	}
	return vms, nil
}

func isSupportedScalewayMachine(id string) bool {
	return strings.HasPrefix(id, "PLAY2-") ||
		strings.HasPrefix(id, "BASIC3-") ||
		strings.HasPrefix(id, "PRO2-")
}

//
// Instance methods
//

// NewInstance creates a new Protos UEFI instance on Scaleway.
func (sw *scaleway) NewInstance(name string, imageID string, originPublicKey string, machineType string, location string) (string, error) {
	var tags []string

	serversResp, err := sw.instanceAPI.ListServers(&instance.ListServersRequest{Zone: scw.Zone(location)})
	if err != nil {
		return "", errors.Wrap(err, "Failed to retrieve servers")
	}
	for _, srv := range serversResp.Servers {
		if srv.Name == name {
			return "", errors.Errorf("There is already an instance with name '%s' on Scaleway, in zone '%s'", name, scw.Zone(location))
		}
	}

	volumeMap := make(map[string]*instance.VolumeServerTemplate)
	log.Infof("Deploying Scaleway VM using image '%s'", imageID)
	ipreq := true
	enableIPv6 := false
	bootType := instance.BootTypeLocal
	req := &instance.CreateServerRequest{
		Name:              name,
		Zone:              scw.Zone(location),
		CommercialType:    machineType,
		DynamicIPRequired: &ipreq,
		EnableIPv6:        &enableIPv6,
		BootType:          &bootType,
		Image:             &imageID,
		Volumes:           volumeMap,
		Project:           &sw.credentials.projectID,
		Tags:              tags,
	}

	srvResp, err := sw.instanceAPI.CreateServer(req)
	if err != nil {
		return "", errors.Wrap(err, "Failed to create VM")
	}
	log.Infof("Created server '%s' (%s)", srvResp.Server.Name, srvResp.Server.ID)

	if err := sw.setServerInitMetadata(srvResp.Server.ID, originPublicKey, location); err != nil {
		return "", err
	}

	return srvResp.Server.ID, nil
}

func (sw *scaleway) DeleteInstance(id string, location string) error {
	zone := scw.Zone(location)
	resp, err := sw.instanceAPI.GetServer(&instance.GetServerRequest{ServerID: id, Zone: zone})
	if err != nil {
		if isScalewayNotFoundError(err) {
			return errors.Wrapf(provisioners.ErrInstanceNotFound, "Scaleway instance '%s'", id)
		}
		return errors.Wrapf(err, "Failed to retrieve instance '%s'", id)
	}

	server := resp.Server
	var sbsVolumeIDs []string
	for _, vol := range server.Volumes {
		if vol == nil || vol.ID == "" {
			continue
		}
		if strings.HasPrefix(string(vol.VolumeType), "sbs") {
			sbsVolumeIDs = append(sbsVolumeIDs, vol.ID)
		}
	}

	switch server.State {
	case instance.ServerStateStopped, instance.ServerStateStoppedInPlace:
		err = sw.instanceAPI.DeleteServer(&instance.DeleteServerRequest{Zone: zone, ServerID: id})
	default:
		_, err = sw.instanceAPI.ServerAction(&instance.ServerActionRequest{
			Zone:     zone,
			ServerID: id,
			Action:   instance.ServerActionTerminate,
		})
	}
	if err != nil {
		return errors.Wrapf(err, "Failed to delete instance '%s'", id)
	}

	if len(sbsVolumeIDs) > 0 {
		sw.waitForServerDeleted(id, location)
		for _, volID := range sbsVolumeIDs {
			if delErr := sw.DeleteVolume(volID, location); delErr != nil && !isScalewayNotFoundError(delErr) {
				log.Warnf("Failed to delete Scaleway SBS volume '%s' for deleted instance '%s': %v", volID, id, delErr)
			}
		}
	}
	return nil
}

func (sw *scaleway) waitForServerDeleted(id string, location string) {
	zone := scw.Zone(location)
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		_, err := sw.instanceAPI.GetServer(&instance.GetServerRequest{ServerID: id, Zone: zone})
		if isScalewayNotFoundError(err) {
			return
		}
		time.Sleep(2 * time.Second)
	}
}

func (sw *scaleway) StartInstance(id string, location string) error {
	if err := sw.ensureBootVolume(id, location); err != nil {
		return err
	}
	startReq := &instance.ServerActionAndWaitRequest{
		ServerID: id,
		Zone:     scw.Zone(location),
		Action:   instance.ServerActionPoweron,
	}
	err := sw.instanceAPI.ServerActionAndWait(startReq)
	if err != nil {
		return errors.Wrap(err, "Failed to start Scaleway instance")
	}
	return nil
}

func (sw *scaleway) StopInstance(id string, location string) error {
	stopReq := &instance.ServerActionAndWaitRequest{
		ServerID: id,
		Zone:     scw.Zone(location),
		Action:   instance.ServerActionPoweroff,
	}
	err := sw.instanceAPI.ServerActionAndWait(stopReq)
	if err != nil {
		return errors.Wrap(err, "Failed to stop Scaleway instance")
	}
	return nil
}

func (sw *scaleway) GetInstanceInfo(id string, location string) (provisioners.InstanceInfo, error) {
	resp, err := sw.instanceAPI.GetServer(&instance.GetServerRequest{ServerID: id, Zone: scw.Zone(location)})
	if err != nil {
		if isScalewayNotFoundError(err) {
			return provisioners.InstanceInfo{}, errors.Wrapf(provisioners.ErrInstanceNotFound, "Scaleway instance '%s'", id)
		}
		return provisioners.InstanceInfo{}, errors.Wrapf(err, "Failed to retrieve Scaleway instance (%s) information", id)
	}
	info := provisioners.InstanceInfo{
		ID:                 id,
		Name:               resp.Server.Name,
		Kind:               provisioners.KindCloudVM,
		ProviderResourceID: id,
		Location:           string(scw.Zone(location)),
		Status:             transformStatus(resp.Server.State),
	}
	publicIP, err := scalewayServerPublicIP(resp.Server)
	if err != nil {
		log.Debugf("Scaleway server '%s' (%s) has no public IP yet: %s", resp.Server.Name, id, err.Error())
	} else {
		info.PublicIP = publicIP
	}
	for _, svol := range resp.Server.Volumes {
		name := ""
		if svol.Name != nil {
			name = *svol.Name
		}
		var size uint64
		if svol.Size != nil {
			size = uint64(*svol.Size)
		}
		info.Volumes = append(info.Volumes, provisioners.VolumeInfo{VolumeID: svol.ID, Name: name, Size: size})
	}
	return info, nil
}

//
// Images methods
//

func (sw *scaleway) GetImages() (map[string]provisioners.ImageInfo, error) {
	images := map[string]provisioners.ImageInfo{}
	locations := sw.SupportedLocations()
	for _, location := range locations {
		resp, err := sw.instanceAPI.ListImages(&instance.ListImagesRequest{Zone: scw.Zone(location)})
		if err != nil {
			return images, errors.Wrap(err, "Failed to retrieve account images from Scaleway")
		}
		for _, img := range resp.Images {
			if info, ok := scalewayProtosImageInfo(img, location); ok {
				images[img.ID] = info
			} else {
				images[img.ID] = provisioners.ImageInfo{Name: img.Name, ID: img.ID, Location: location}
			}
		}
	}
	return images, nil
}

func (sw *scaleway) GetProtosImages() (map[string]provisioners.ImageInfo, error) {
	images := map[string]provisioners.ImageInfo{}
	locations := sw.SupportedLocations()
	for _, location := range locations {
		resp, err := sw.instanceAPI.ListImages(&instance.ListImagesRequest{Zone: scw.Zone(location)})
		if err != nil {
			return images, errors.Wrap(err, "Failed to retrieve account images from Scaleway")
		}
		for _, img := range resp.Images {
			if info, ok := scalewayProtosImageInfo(img, location); ok {
				images[img.ID] = info
			}
		}
	}

	return images, nil
}

// AddImage downloads an image from url, verifies its SHA256 digest, and imports it
// natively via Scaleway Object Storage and Block Storage snapshot import.
func (sw *scaleway) AddImage(url string, hash string, version string, location string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	tmpFile, err := os.CreateTemp("", "protos-scaleway-download-*")
	if err != nil {
		return "", errors.Wrap(err, "Failed to add Protos image to Scaleway")
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		tmpFile.Close()
		return "", errors.Wrap(err, "Failed to add Protos image to Scaleway")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tmpFile.Close()
		return "", errors.Wrap(err, "Failed to download Protos image for Scaleway")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		tmpFile.Close()
		return "", errors.Errorf("Failed to download Protos image for Scaleway: HTTP %d", resp.StatusCode)
	}

	digest := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, digest), resp.Body); err != nil {
		tmpFile.Close()
		return "", errors.Wrap(err, "Failed to save downloaded Protos image for Scaleway")
	}
	if err := tmpFile.Close(); err != nil {
		return "", errors.Wrap(err, "Failed to close downloaded Protos image for Scaleway")
	}

	gotHash := hex.EncodeToString(digest.Sum(nil))
	if expected := strings.ToLower(strings.TrimSpace(hash)); expected != "" && gotHash != expected {
		return "", errors.Errorf("Failed to add Protos image to Scaleway: sha256 mismatch (got %s, want %s)", gotHash, expected)
	}

	return sw.uploadImageFromPath(ctx, tmpPath, version, location, nil)
}

// UploadLocalImage converts a local .raw disk image to a sparse QCOW2 image (or uses an
// existing .qcow2 as-is), stages it in Scaleway Object Storage, imports it directly into
// a Scaleway Block Storage (SBS) snapshot, creates an x86_64 UEFI Instance Image, and
// deletes the temporary Object Storage object.
func (sw *scaleway) UploadLocalImage(ctx context.Context, imagePath string, imageName string, location string, timeout time.Duration, progress provisioners.UploadProgressFunc) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return sw.uploadImageFromPath(ctx, imagePath, imageName, location, progress)
}

func (sw *scaleway) uploadImageFromPath(ctx context.Context, imagePath string, imageName string, location string, progress provisioners.UploadProgressFunc) (string, error) {
	errMsg := "Failed to upload Protos image to Scaleway"
	if sw.s3Client == nil {
		return "", errors.Wrap(errors.New("Scaleway Object Storage client is not initialized"), errMsg)
	}

	zone := scw.Zone(location)
	region, err := zone.Region()
	if err != nil {
		return "", errors.Wrapf(err, "%s: invalid Scaleway zone '%s'", errMsg, location)
	}

	names, err := provisioners.NewProtosCloudImageNames(imageName, time.Now())
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	log.Infof("Preparing QCOW2 image from '%s' for Scaleway SBS import", imagePath)
	prepared, err := prepareQCOW2ForUpload(imagePath)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	defer prepared.Cleanup()

	bucket := scalewayStagingBucketName(sw.credentials.projectID, string(region))
	objectKey := "images/" + names.ImageName + ".qcow2"

	log.Infof("Ensuring Scaleway Object Storage staging bucket '%s' in '%s'", bucket, region)
	if err := sw.s3Client.ensureBucket(ctx, string(region), bucket); err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	log.Infof("Uploading QCOW2 image (%d bytes) to Scaleway Object Storage '%s/%s'", prepared.FileSize, bucket, objectKey)
	if err := sw.s3Client.putObjectFile(ctx, string(region), bucket, objectKey, prepared.Path, prepared.FileSize, prepared.SHA256Hex, progress); err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if delErr := sw.s3Client.deleteObject(cleanupCtx, string(region), bucket, objectKey); delErr != nil {
			log.Warnf("Failed to delete Scaleway staging object '%s/%s': %v", bucket, objectKey, delErr)
		}
	}()

	snapSize := scalewaySnapshotSize(prepared.VirtualSize)
	log.Infof("Importing Scaleway Block Storage snapshot '%s' (%d GB) from '%s/%s'", names.SnapshotName, snapSize/scw.GB, bucket, objectKey)
	snapResp, err := sw.blockAPI.ImportSnapshotFromObjectStorage(&block.ImportSnapshotFromObjectStorageRequest{
		Zone:      zone,
		Bucket:    bucket,
		Key:       objectKey,
		Name:      names.SnapshotName,
		ProjectID: sw.credentials.projectID,
		Size:      &snapSize,
	}, scw.WithContext(ctx))
	if err != nil {
		return "", errors.Wrap(err, errMsg+". Error starting Block Storage snapshot import")
	}

	keepSnapshot := false
	defer func() {
		if keepSnapshot {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if delErr := sw.blockAPI.DeleteSnapshot(&block.DeleteSnapshotRequest{
			Zone:       zone,
			SnapshotID: snapResp.ID,
		}, scw.WithContext(cleanupCtx)); delErr != nil && !isScalewayNotFoundError(delErr) {
			log.Warnf("Failed to clean up Scaleway snapshot '%s' after upload failure: %v", snapResp.ID, delErr)
		}
	}()

	available := block.SnapshotStatusAvailable
	waitTimeout := 15 * time.Minute
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && rem < waitTimeout {
			waitTimeout = rem
		}
	}
	retryInterval := 3 * time.Second
	if _, err := sw.blockAPI.WaitForSnapshot(&block.WaitForSnapshotRequest{
		Zone:           zone,
		SnapshotID:     snapResp.ID,
		TerminalStatus: &available,
		Timeout:        &waitTimeout,
		RetryInterval:  &retryInterval,
	}, scw.WithContext(ctx)); err != nil {
		return "", errors.Wrap(err, errMsg+". Error waiting for Block Storage snapshot import")
	}

	log.Infof("Creating Scaleway image '%s' from Block Storage snapshot '%s'", names.ImageName, snapResp.ID)
	imageResp, err := sw.instanceAPI.CreateImage(&instance.CreateImageRequest{
		Name:       names.ImageName,
		Arch:       instance.ArchX86_64,
		RootVolume: snapResp.ID,
		Zone:       zone,
		Project:    &sw.credentials.projectID,
	}, scw.WithContext(ctx))
	if err != nil {
		return "", errors.Wrap(err, errMsg+". Error creating Scaleway image from snapshot")
	}
	keepSnapshot = true

	log.Infof("Protos image '%s' (%s) created from SBS snapshot '%s'", names.ImageName, imageResp.Image.ID, snapResp.ID)
	return imageResp.Image.ID, nil
}

func scalewaySnapshotSize(virtualSize uint64) scw.Size {
	if virtualSize == 0 {
		return scalewayMinSnapshotSize
	}
	sizeBytes := scw.Size(virtualSize)
	if remainder := sizeBytes % scw.GB; remainder != 0 {
		sizeBytes += scw.GB - remainder
	}
	if sizeBytes < scalewayMinSnapshotSize {
		return scalewayMinSnapshotSize
	}
	return sizeBytes
}

func (sw *scaleway) RemoveImage(name string, location string) error {
	errMsg := fmt.Sprintf("Failed to remove image '%s' in '%s'", name, location)
	if location == "" {
		return errors.Wrap(fmt.Errorf("location is required for Scaleway"), errMsg)
	}
	images, err := sw.GetProtosImages()
	if err != nil {
		return errors.Wrap(err, errMsg)
	}
	var matches []provisioners.ImageInfo
	for _, img := range images {
		if img.Location == location && provisioners.ProtosImageMatchesRef(img, name) {
			matches = append(matches, img)
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("%s: could not find image '%s'", errMsg, name)
	}
	if len(matches) > 1 {
		return fmt.Errorf("%s: image reference '%s' matches multiple images; use the full image name or provider id", errMsg, name)
	}
	id := matches[0].ID
	zone := scw.Zone(location)
	img, err := sw.instanceAPI.GetImage(&instance.GetImageRequest{ImageID: id, Zone: zone})
	if err != nil {
		return errors.Wrap(err, errMsg)
	}

	if err := sw.instanceAPI.DeleteImage(&instance.DeleteImageRequest{ImageID: id, Zone: zone}); err != nil {
		return errors.Wrap(err, errMsg)
	}

	if img.Image != nil && img.Image.RootVolume != nil && img.Image.RootVolume.ID != "" {
		snapID := img.Image.RootVolume.ID
		if err := sw.blockAPI.DeleteSnapshot(&block.DeleteSnapshotRequest{SnapshotID: snapID, Zone: zone}); err != nil {
			if !isScalewayNotFoundError(err) {
				return errors.Wrap(err, errMsg)
			}
			if err := sw.instanceAPI.DeleteSnapshot(&instance.DeleteSnapshotRequest{SnapshotID: snapID, Zone: zone}); err != nil && !isScalewayNotFoundError(err) {
				return errors.Wrap(err, errMsg)
			}
		}
	}

	return nil
}

func scalewayProtosImageInfo(img *instance.Image, location string) (provisioners.ImageInfo, bool) {
	if img == nil {
		return provisioners.ImageInfo{}, false
	}
	if logicalName, _, ok := provisioners.ParseProtosCloudObjectName(img.Name); ok {
		return provisioners.ProtosCloudImageInfo(img.ID, img.Name, location, logicalName), true
	}
	if strings.HasPrefix(img.Name, "protos-") {
		return provisioners.ProtosCloudImageInfo(img.ID, img.Name, location, strings.TrimPrefix(img.Name, "protos-")), true
	}
	return provisioners.ImageInfo{}, false
}

//
// Volumes methods
//

func (sw *scaleway) NewVolume(name string, size int, location string) (string, error) {
	sizeVolume := blockVolumeSize(size)
	createVolumeReq := &block.CreateVolumeRequest{
		Name:      name,
		ProjectID: sw.credentials.projectID,
		Zone:      scw.Zone(location),
		FromEmpty: &block.CreateVolumeRequestFromEmpty{Size: sizeVolume},
	}

	targetVolumeResp, err := sw.blockAPI.CreateVolume(createVolumeReq)
	if err != nil {
		return "", errors.Wrap(err, "Failed to create Scaleway volume")
	}
	available := block.VolumeStatusAvailable
	if _, err := sw.blockAPI.WaitForVolume(&block.WaitForVolumeRequest{
		VolumeID:       targetVolumeResp.ID,
		Zone:           scw.Zone(location),
		TerminalStatus: &available,
	}); err != nil {
		return "", errors.Wrap(err, "Failed waiting for Scaleway volume")
	}
	return targetVolumeResp.ID, nil
}

func (sw *scaleway) DeleteVolume(id string, location string) error {
	if err := sw.deleteVolume(id, location); err == nil {
		return sw.waitForVolumeDeleted(id, location)
	} else if isScalewayNotFoundError(err) {
		return nil
	} else {
		log.Debugf("Failed to delete Scaleway volume '%s' before detach: %s", id, err.Error())
	}

	if err := sw.detachVolume(id, location); err != nil {
		if isScalewayNotFoundError(err) {
			return nil
		}
		if !isScalewayVolumeNotAttachedError(err) {
			return errors.Wrapf(err, "Failed to detach Scaleway volume '%s'", id)
		}
	}

	if err := sw.waitForVolumeAvailable(id, location); err != nil {
		if isScalewayNotFoundError(err) {
			return nil
		}
		log.Debugf("Failed waiting for Scaleway volume '%s' after detach: %s", id, err.Error())
	}

	var lastErr error
	for attempt := 0; attempt < 12; attempt++ {
		err := sw.deleteVolume(id, location)
		if err == nil {
			return sw.waitForVolumeDeleted(id, location)
		}
		if isScalewayNotFoundError(err) {
			return nil
		}
		lastErr = err
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}
	return errors.Wrapf(lastErr, "Failed to delete Scaleway volume '%s'", id)
}

func (sw *scaleway) deleteVolume(id string, location string) error {
	blockDeleteReq := &block.DeleteVolumeRequest{
		VolumeID: id,
		Zone:     scw.Zone(location),
	}
	if err := sw.blockAPI.DeleteVolume(blockDeleteReq); err == nil {
		return nil
	} else if !isScalewayNotFoundError(err) {
		return errors.Wrapf(err, "Failed to delete Scaleway block volume '%s'", id)
	} else {
		log.Debugf("Scaleway volume '%s' is not managed by the Block API; trying the Instance API", id)
	}

	instanceDeleteReq := &instance.DeleteVolumeRequest{
		VolumeID: id,
		Zone:     scw.Zone(location),
	}
	if err := sw.instanceAPI.DeleteVolume(instanceDeleteReq); err != nil {
		return errors.Wrapf(err, "Failed to delete Scaleway volume '%s'", id)
	}
	return nil
}

func (sw *scaleway) waitForVolumeDeleted(id string, location string) error {
	const (
		timeout       = 2 * time.Minute
		retryInterval = time.Second
	)

	deadline := time.Now().Add(timeout)
	for {
		absent, err := sw.volumeDeleted(id, location)
		if err != nil {
			return err
		}
		if absent {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Errorf("Timed out verifying deletion of Scaleway volume '%s'", id)
		}
		time.Sleep(retryInterval)
	}
}

func (sw *scaleway) volumeDeleted(id string, location string) (bool, error) {
	zone := scw.Zone(location)
	if _, err := sw.blockAPI.GetVolume(&block.GetVolumeRequest{Zone: zone, VolumeID: id}); err == nil {
		return false, nil
	} else if !isScalewayNotFoundError(err) {
		return false, errors.Wrapf(err, "Failed to verify deletion of Scaleway block volume '%s'", id)
	}

	if _, err := sw.instanceAPI.GetVolume(&instance.GetVolumeRequest{Zone: zone, VolumeID: id}); err == nil {
		return false, nil
	} else if !isScalewayNotFoundError(err) {
		return false, errors.Wrapf(err, "Failed to verify deletion of Scaleway Instance API volume '%s'", id)
	}
	return true, nil
}

func (sw *scaleway) detachVolume(id string, location string) error {
	zone := scw.Zone(location)
	volume, err := sw.blockAPI.GetVolume(&block.GetVolumeRequest{Zone: zone, VolumeID: id})
	if err == nil {
		for _, reference := range volume.References {
			if reference == nil || reference.ProductResourceType != "instance_server" {
				continue
			}
			_, err = sw.instanceAPI.DetachServerVolume(&instance.DetachServerVolumeRequest{
				Zone:     zone,
				ServerID: reference.ProductResourceID,
				VolumeID: id,
			})
			return err
		}
		return errors.New("volume should be attached to a server")
	}
	if !isScalewayNotFoundError(err) {
		return err
	}

	_, err = sw.instanceAPI.DetachVolume(&instance.DetachVolumeRequest{
		Zone:          zone,
		VolumeID:      id,
		IsBlockVolume: boolPtr(false),
	})
	return err
}

func (sw *scaleway) waitForVolumeAvailable(id string, location string) error {
	timeout := 2 * time.Minute
	retry := 5 * time.Second
	if _, err := sw.instanceAPI.WaitForVolume(&instance.WaitForVolumeRequest{
		VolumeID:      id,
		Zone:          scw.Zone(location),
		Timeout:       &timeout,
		RetryInterval: &retry,
	}); err == nil {
		return nil
	} else if !isScalewayNotFoundError(err) {
		return err
	}

	available := block.VolumeStatusAvailable
	if _, err := sw.blockAPI.WaitForVolume(&block.WaitForVolumeRequest{
		VolumeID:       id,
		Zone:           scw.Zone(location),
		Timeout:        &timeout,
		RetryInterval:  &retry,
		TerminalStatus: &available,
	}); err != nil {
		return err
	}
	return nil
}

func isScalewayNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var notFound *scw.ResourceNotFoundError
	return errors.As(err, &notFound)
}

func isScalewayPermissionsError(err error) bool {
	if err == nil {
		return false
	}
	var perms *scw.PermissionsDeniedError
	if errors.As(err, &perms) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "insufficient permissions")
}

func isScalewayVolumeNotAttachedError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "volume should be attached to a server")
}

func (sw *scaleway) AttachVolume(volumeID string, instanceID string, location string) error {
	attachVolumeReq := &instance.AttachVolumeRequest{
		Zone:     scw.Zone(location),
		VolumeID: volumeID,
		ServerID: instanceID,
	}
	_, err := sw.instanceAPI.AttachVolume(attachVolumeReq)
	if err != nil {
		return errors.Wrapf(err, "Failed to attach Scaleway volume '%s' to instance '%s'", volumeID, instanceID)
	}
	return nil
}

func (sw *scaleway) DettachVolume(volumeID string, instanceID string, location string) error {
	detachVolumeReq := &instance.DetachVolumeRequest{
		Zone:          scw.Zone(location),
		VolumeID:      volumeID,
		IsBlockVolume: boolPtr(true),
	}
	_, err := sw.instanceAPI.DetachVolume(detachVolumeReq)
	if err != nil {
		return errors.Wrapf(err, "Failed to detach Scaleway volume '%s' from instance '%s'", volumeID, instanceID)
	}
	return nil
}

func blockVolumeSize(sizeMiB int) scw.Size {
	if sizeMiB <= 0 {
		return scw.GB
	}
	sizeBytes := scw.Size(uint64(sizeMiB) * 1024 * 1024)
	if remainder := sizeBytes % scw.GB; remainder != 0 {
		sizeBytes += scw.GB - remainder
	}
	return sizeBytes
}

func boolPtr(value bool) *bool {
	return &value
}

func (sw *scaleway) setServerInitMetadata(id string, originPublicKey string, location string) error {
	userData, err := scalewayInitUserData(originPublicKey)
	if err != nil {
		return errors.Wrapf(err, "Failed to build Scaleway cloud-init user data for instance '%s'", id)
	}
	if err := sw.instanceAPI.SetServerUserData(&instance.SetServerUserDataRequest{
		Zone:     scw.Zone(location),
		ServerID: id,
		Key:      "cloud-init",
		Content:  strings.NewReader(userData),
	}); err != nil {
		return errors.Wrapf(err, "Failed to set Scaleway cloud-init user data for instance '%s'", id)
	}
	return nil
}

func scalewayInitUserData(originPublicKey string) (string, error) {
	payload := struct {
		Protos struct {
			InitOriginPublicKey string `json:"init_origin_public_key"`
		} `json:"protos"`
	}{}
	payload.Protos.InitOriginPublicKey = strings.TrimSpace(originPublicKey)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded) + "\n", nil
}

func (sw *scaleway) ensureBootVolume(id string, location string) error {
	resp, err := sw.instanceAPI.GetServer(&instance.GetServerRequest{ServerID: id, Zone: scw.Zone(location)})
	if err != nil {
		return errors.Wrapf(err, "Failed to retrieve Scaleway instance '%s' before start", id)
	}
	if len(resp.Server.Volumes) == 0 {
		return nil
	}

	volumes := make(map[string]*instance.VolumeServerTemplate, len(resp.Server.Volumes))
	bootSlot := ""
	if _, ok := resp.Server.Volumes["0"]; ok {
		bootSlot = "0"
	} else {
		for slot, volume := range resp.Server.Volumes {
			if bootSlot == "" && !strings.HasPrefix(string(volume.VolumeType), "sbs") {
				bootSlot = slot
			}
		}
		if bootSlot == "" {
			for slot := range resp.Server.Volumes {
				bootSlot = slot
				break
			}
		}
	}

	needsUpdate := false
	for slot, volume := range resp.Server.Volumes {
		volumeID := volume.ID
		boot := slot == bootSlot
		volumes[slot] = &instance.VolumeServerTemplate{ID: &volumeID, Boot: &boot}
		if volume.Boot != boot {
			needsUpdate = true
		}
	}
	if !needsUpdate {
		return nil
	}

	log.Infof("Configuring Scaleway boot volume '%s' for instance '%s'", resp.Server.Volumes[bootSlot].ID, id)
	_, err = sw.instanceAPI.UpdateServer(&instance.UpdateServerRequest{
		Zone:     scw.Zone(location),
		ServerID: id,
		Volumes:  &volumes,
	})
	if err != nil {
		return errors.Wrapf(err, "Failed to configure Scaleway boot volume for instance '%s'", id)
	}
	return nil
}

func scalewayServerPublicIP(server *instance.Server) (string, error) {
	if server == nil {
		return "", errors.New("Scaleway server is nil")
	}
	var fallback string
	for _, publicIP := range server.PublicIPs {
		if publicIP == nil || publicIP.Address == nil {
			continue
		}
		if publicIP.Address.To4() != nil {
			return publicIP.Address.String(), nil
		}
		if fallback == "" {
			fallback = publicIP.Address.String()
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", errors.Errorf("Scaleway server '%s' has no public IP", server.Name)
}
