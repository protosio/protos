package hetzner

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hetznercloud/hcloud-go/v2/hcloud"
	"github.com/hetznercloud/hcloud-go/v2/hcloud/exp/actionutil"
	"github.com/pkg/errors"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/provisioners"
	"github.com/protosio/protos/internal/util"
	"golang.org/x/crypto/ssh"
)

const (
	hetznerAuthAPIKey = "API_KEY"

	hetznerUploadSSHKeyName    = "protos-upload-key"
	hetznerUploadServerName    = "protos-image-uploader"
	hetznerUploadTargetDiskGB  = 40
	hetznerUploadBaseImageName = "ubuntu-24.04"

	hetznerLabelManaged       = "protos-managed"
	hetznerLabelImage         = "protos-image"
	hetznerLabelImageName     = "protos-image-name"
	hetznerLabelImageLocation = "protos-image-location"
	hetznerLabelImageCreated  = "protos-image-created"
	hetznerLabelTemporary     = "protos-temporary"
)

var (
	hetznerAuthFields       = []string{hetznerAuthAPIKey}
	hetznerDefaultLocations = []string{"fsn1", "nbg1", "hel1", "ash", "hil", "sin"}
	log                     = util.GetLogger("provisioner.hetzner")
)

const Type = provisioners.Type("hetzner")

type hetznerCredentials struct {
	apiKey string
}

type hetzner struct {
	provisioners.ProvisionerMetadata

	sm          *pcrypto.Manager
	credentials *hetznerCredentials
	client      *hcloud.Client
	locations   []string
}

func NewFactory() provisioners.ProvisionerFactory {
	return provisioners.NewTypedProvisionerFactory(Type, hetznerAuthFields, decodeHetznerCredentials, newHetznerClient)
}

func newHetznerClient(metadata provisioners.ProvisionerMetadata, deps provisioners.ProvisionerDeps, credentials hetznerCredentials) (provisioners.Provisioner, error) {
	if deps.SecretManager == nil {
		return nil, errors.New("secret manager is nil")
	}
	return &hetzner{
		ProvisionerMetadata: metadata,
		sm:                  deps.SecretManager,
		credentials:         &credentials,
	}, nil
}

func decodeHetznerCredentials(auth map[string]string) (hetznerCredentials, error) {
	if len(auth) == 0 {
		return hetznerCredentials{}, errors.New("Hetzner credentials are required")
	}

	credentials := hetznerCredentials{}
	for key, value := range auth {
		if strings.TrimSpace(value) == "" {
			return hetznerCredentials{}, errors.Errorf("Credentials field '%s' is empty", key)
		}
		switch key {
		case hetznerAuthAPIKey:
			credentials.apiKey = strings.TrimSpace(value)
		default:
			return hetznerCredentials{}, errors.Errorf("Credentials field '%s' not supported by Hetzner cloud provider", key)
		}
	}

	if credentials.apiKey == "" {
		return hetznerCredentials{}, errors.Errorf("Credentials field '%s' is required", hetznerAuthAPIKey)
	}
	return credentials, nil
}

func (hz *hetzner) Init() error {
	hz.client = hcloud.NewClient(
		hcloud.WithToken(hz.credentials.apiKey),
		hcloud.WithApplication("protos", "0.1.0"),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	locations, err := hz.client.Location.All(ctx)
	if err != nil {
		return errors.Wrap(err, "Failed to init Hetzner client")
	}
	hz.locations = hz.locations[:0]
	for _, location := range locations {
		hz.locations = append(hz.locations, location.Name)
	}
	sort.Strings(hz.locations)
	return nil
}

func (hz *hetzner) SupportedLocations() []string {
	if len(hz.locations) == 0 {
		return append([]string(nil), hetznerDefaultLocations...)
	}
	return append([]string(nil), hz.locations...)
}

func (hz *hetzner) SupportedMachines(location string) (map[string]provisioners.MachineSpec, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	serverTypes, err := hz.client.ServerType.All(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "Failed to retrieve Hetzner server types")
	}

	vms := map[string]provisioners.MachineSpec{}
	for _, serverType := range serverTypes {
		if serverType.Architecture != hcloud.ArchitectureX86 && serverType.Architecture != hcloud.ArchitectureARM {
			continue
		}
		if !hetznerServerTypeAvailableIn(serverType, location) {
			continue
		}
		vms[serverType.Name] = provisioners.MachineSpec{
			Cores:                uint32(serverType.Cores),
			Memory:               uint32(serverType.Memory * 1024),
			DefaultStorage:       uint32(serverType.Disk),
			Baremetal:            false,
			Bandwidth:            0,
			IncludedDataTransfer: hetznerIncludedTrafficGiB(serverType, location),
			PriceMonthly:         hetznerMonthlyPrice(serverType, location),
		}
	}
	return vms, nil
}

func (hz *hetzner) NewInstance(name string, imageID string, originPublicKey string, machineType string, location string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if existing, _, err := hz.client.Server.GetByName(ctx, name); err != nil {
		return "", errors.Wrap(err, "Failed to retrieve Hetzner servers")
	} else if existing != nil {
		return "", errors.Errorf("There is already an instance with name '%s' on Hetzner", name)
	}

	serverType, _, err := hz.client.ServerType.Get(ctx, machineType)
	if err != nil {
		return "", errors.Wrapf(err, "Failed to retrieve Hetzner server type '%s'", machineType)
	}
	if serverType == nil {
		return "", errors.Errorf("Hetzner server type '%s' not found", machineType)
	}
	image, err := hz.getImageForArch(ctx, imageID, serverType.Architecture)
	if err != nil {
		return "", err
	}
	if image.Architecture != "" && image.Architecture != serverType.Architecture {
		return "", errors.Errorf("Hetzner image '%s' has architecture '%s' which does not match server type '%s' ('%s')",
			imageID, image.Architecture, serverType.Name, serverType.Architecture)
	}
	serverLocation, _, err := hz.client.Location.Get(ctx, location)
	if err != nil {
		return "", errors.Wrapf(err, "Failed to retrieve Hetzner location '%s'", location)
	}
	if serverLocation == nil {
		return "", errors.Errorf("Hetzner location '%s' not found", location)
	}

	startAfterCreate := false
	log.Infof("Deploying Hetzner VM using image '%s'", imageID)
	userData, err := hetznerInitUserData(originPublicKey)
	if err != nil {
		return "", errors.Wrap(err, "Failed to build Hetzner user data")
	}
	result, _, err := hz.client.Server.Create(ctx, hcloud.ServerCreateOpts{
		Name:             name,
		ServerType:       serverType,
		Image:            image,
		Location:         serverLocation,
		UserData:         userData,
		StartAfterCreate: &startAfterCreate,
		Labels: map[string]string{
			hetznerLabelManaged: "true",
		},
	})
	if err != nil {
		return "", errors.Wrap(err, "Failed to create Hetzner VM")
	}
	if err := hz.waitForActions(ctx, actionutil.AppendNext(result.Action, result.NextActions)...); err != nil {
		return "", errors.Wrap(err, "Failed waiting for Hetzner VM creation")
	}
	log.Infof("Created Hetzner server '%s' (%d)", result.Server.Name, result.Server.ID)
	return strconv.FormatInt(result.Server.ID, 10), nil
}

func (hz *hetzner) DeleteInstance(id string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	server, err := hz.getServer(ctx, id)
	if err != nil {
		return err
	}
	if server == nil {
		return errors.Wrapf(provisioners.ErrInstanceNotFound, "Hetzner instance '%s'", id)
	}

	result, _, err := hz.client.Server.DeleteWithResult(ctx, server)
	if err != nil {
		return errors.Wrapf(err, "Failed to delete Hetzner instance '%s'", id)
	}
	if result != nil && result.Action != nil {
		if err := hz.waitForActions(ctx, result.Action); err != nil {
			return errors.Wrapf(err, "Failed waiting for Hetzner instance '%s' delete", id)
		}
	}
	if err := hz.deleteSSHKeysByName(ctx, server.Name); err != nil {
		log.Warnf("Failed to delete Hetzner SSH key for instance '%s': %s", server.Name, err.Error())
	}
	return nil
}

func (hz *hetzner) StartInstance(id string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	server, err := hz.getServer(ctx, id)
	if err != nil {
		return err
	}
	if server == nil {
		return errors.Wrapf(provisioners.ErrInstanceNotFound, "Hetzner instance '%s'", id)
	}
	if server.Status == hcloud.ServerStatusRunning {
		return nil
	}
	action, _, err := hz.client.Server.Poweron(ctx, server)
	if err != nil {
		return errors.Wrapf(err, "Failed to start Hetzner instance '%s'", id)
	}
	return hz.waitForActions(ctx, action)
}

func (hz *hetzner) StopInstance(id string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	server, err := hz.getServer(ctx, id)
	if err != nil {
		return err
	}
	if server == nil {
		return errors.Wrapf(provisioners.ErrInstanceNotFound, "Hetzner instance '%s'", id)
	}
	if server.Status == hcloud.ServerStatusOff {
		return nil
	}
	action, _, err := hz.client.Server.Poweroff(ctx, server)
	if err != nil {
		return errors.Wrapf(err, "Failed to stop Hetzner instance '%s'", id)
	}
	return hz.waitForActions(ctx, action)
}

func (hz *hetzner) GetInstanceInfo(id string, location string) (provisioners.InstanceInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	server, err := hz.getServer(ctx, id)
	if err != nil {
		return provisioners.InstanceInfo{}, err
	}
	if server == nil {
		return provisioners.InstanceInfo{}, errors.Wrapf(provisioners.ErrInstanceNotFound, "Hetzner instance '%s'", id)
	}

	info := provisioners.InstanceInfo{
		ID:                 strconv.FormatInt(server.ID, 10),
		Name:               server.Name,
		Kind:               provisioners.KindCloudVM,
		ProviderResourceID: strconv.FormatInt(server.ID, 10),
		Status:             transformStatus(server.Status),
	}
	if server.Location != nil {
		info.Location = server.Location.Name
	} else {
		info.Location = location
	}
	if !server.PublicNet.IPv4.IsUnspecified() {
		info.PublicIP = server.PublicNet.IPv4.IP.String()
	} else if !server.PublicNet.IPv6.IsUnspecified() {
		info.PublicIP = server.PublicNet.IPv6.IP.String()
	}
	for _, volume := range server.Volumes {
		info.Volumes = append(info.Volumes, provisioners.VolumeInfo{
			VolumeID: strconv.FormatInt(volume.ID, 10),
			Name:     volume.Name,
			Size:     uint64(volume.Size) * 1024 * 1024 * 1024,
		})
	}
	return info, nil
}

func (hz *hetzner) GetImages() (map[string]provisioners.ImageInfo, error) {
	return hz.getImages(false)
}

func (hz *hetzner) GetProtosImages() (map[string]provisioners.ImageInfo, error) {
	return hz.getImages(true)
}

func (hz *hetzner) AddImage(url string, hash string, version string, location string) (string, error) {
	errMsg := "Failed to add Protos image to Hetzner"
	names, err := provisioners.NewProtosCloudImageNames(version, time.Now())
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	arch := detectHetznerImageArchitecture("", version+" "+url)
	key, sshKey, server, err := hz.createImageUploadServerForArch(location, arch)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	defer hz.cleanImageUploadServer(server)
	defer hz.cleanImageSSHKey(sshKey)

	sshClient, err := hz.connectImageUploadServer(server, key)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	defer sshClient.Close()

	remoteImage := "/tmp/" + sanitizeRemoteName(names.ImageName)
	log.Info("Downloading Protos image on Hetzner upload server")
	downloadCmd := fmt.Sprintf("(command -v wget >/dev/null && wget -O %s %s) || (command -v curl >/dev/null && curl -L -o %s %s)",
		shellQuote(remoteImage), shellQuote(url), shellQuote(remoteImage), shellQuote(url))
	out, err := pcrypto.ExecuteCommand(downloadCmd, sshClient)
	if err != nil {
		log.Errorf("Error downloading Protos VM image: %s", out)
		return "", errors.Wrap(err, errMsg+". Error downloading Protos VM image")
	}
	if err := verifyRemoteDigest(sshClient, remoteImage, hash); err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	if err := writeRemoteImageToDisk(sshClient, remoteImage); err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	imageID, err := hz.snapshotImageServer(server, names, location)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	return imageID, nil
}

func (hz *hetzner) UploadLocalImage(ctx context.Context, imagePath string, imageName string, location string, timeout time.Duration, progress provisioners.UploadProgressFunc) (id string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	errMsg := "Failed to upload Protos image to Hetzner"
	names, err := provisioners.NewProtosCloudImageNames(imageName, time.Now())
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	imageHash, imageSize, err := fileSHA256AndSize(imagePath)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	arch := detectHetznerImageArchitecture(imagePath, imageName)
	log.Infof("Detected Hetzner target architecture '%s' for image '%s' (%d bytes)", arch, imagePath, imageSize)

	key, sshKey, server, err := hz.createImageUploadServerForArch(location, arch)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	defer hz.cleanImageUploadServer(server)
	defer hz.cleanImageSSHKey(sshKey)

	sshClient, err := hz.connectImageUploadServer(server, key)
	if err != nil {
		return "", errors.Wrap(err, errMsg+". Failed to connect to Hetzner rescue server")
	}
	defer sshClient.Close()

	if err := streamLocalImageToRemoteDisk(ctx, sshClient, imagePath, imageSize, imageHash, progress); err != nil {
		return "", errors.Wrap(err, errMsg)
	}

	imageID, err := hz.snapshotImageServer(server, names, location)
	if err != nil {
		return "", errors.Wrap(err, errMsg)
	}
	return imageID, nil
}

func (hz *hetzner) RemoveImage(name string, location string) error {
	errMsg := fmt.Sprintf("Failed to remove image '%s' in '%s'", name, location)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	images, err := hz.listProtosHcloudImages(ctx)
	if err != nil {
		return errors.Wrap(err, errMsg)
	}
	var matches []*hcloud.Image
	for _, image := range images {
		imageInfo, ok := hetznerProtosImageInfo(image)
		if !ok {
			continue
		}
		imageLocation := image.Labels[hetznerLabelImageLocation]
		if provisioners.ProtosImageMatchesRef(imageInfo, name) && (location == "" || imageLocation == "" || imageLocation == location) {
			matches = append(matches, image)
		}
	}
	if len(matches) == 1 {
		if _, err := hz.client.Image.Delete(ctx, matches[0]); err != nil {
			return errors.Wrap(err, errMsg)
		}
		return nil
	}
	if len(matches) > 1 {
		return fmt.Errorf("%s: image reference '%s' matches multiple images; use the full image name or provider id", errMsg, name)
	}
	return fmt.Errorf("%s: could not find image '%s'", errMsg, name)
}

func (hz *hetzner) NewVolume(name string, size int, location string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	serverLocation, _, err := hz.client.Location.Get(ctx, location)
	if err != nil {
		return "", errors.Wrapf(err, "Failed to retrieve Hetzner location '%s'", location)
	}
	if serverLocation == nil {
		return "", errors.Errorf("Hetzner location '%s' not found", location)
	}

	result, _, err := hz.client.Volume.Create(ctx, hcloud.VolumeCreateOpts{
		Name:     name,
		Size:     volumeSizeGiB(size),
		Location: serverLocation,
		Labels: map[string]string{
			hetznerLabelManaged: "true",
		},
	})
	if err != nil {
		return "", errors.Wrap(err, "Failed to create Hetzner volume")
	}
	if err := hz.waitForActions(ctx, actionutil.AppendNext(result.Action, result.NextActions)...); err != nil {
		return "", errors.Wrap(err, "Failed waiting for Hetzner volume")
	}
	return strconv.FormatInt(result.Volume.ID, 10), nil
}

func (hz *hetzner) DeleteVolume(id string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	var lastErr error
	for attempt := 0; ; attempt++ {
		err := hz.deleteVolume(ctx, id)
		if err == nil {
			return nil
		}
		if !isHetznerLockedError(err) {
			return err
		}
		lastErr = err

		wait := time.Duration(attempt+1) * 2 * time.Second
		if wait > 15*time.Second {
			wait = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(lastErr, "Timed out waiting to delete locked Hetzner volume '%s'", id)
		case <-time.After(wait):
		}
	}
}

func (hz *hetzner) deleteVolume(ctx context.Context, id string) error {
	volume, err := hz.getVolume(ctx, id)
	if err != nil {
		return err
	}
	if volume == nil {
		return nil
	}
	if volume.Server != nil {
		action, _, err := hz.client.Volume.Detach(ctx, volume)
		if err != nil {
			return errors.Wrapf(err, "Failed to detach Hetzner volume '%s'", id)
		}
		if err := hz.waitForActions(ctx, action); err != nil {
			return errors.Wrapf(err, "Failed waiting for Hetzner volume '%s' detach", id)
		}
	}
	if _, err := hz.client.Volume.Delete(ctx, volume); err != nil {
		return errors.Wrapf(err, "Failed to delete Hetzner volume '%s'", id)
	}
	return nil
}

func isHetznerLockedError(err error) bool {
	var hcloudErr hcloud.Error
	return stderrors.As(err, &hcloudErr) && hcloudErr.Code == hcloud.ErrorCodeLocked
}

func (hz *hetzner) AttachVolume(volumeID string, instanceID string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	volume, err := hz.getVolume(ctx, volumeID)
	if err != nil {
		return err
	}
	if volume == nil {
		return errors.Wrapf(provisioners.ErrVolumeNotFound, "Hetzner volume '%s'", volumeID)
	}
	server, err := hz.getServer(ctx, instanceID)
	if err != nil {
		return err
	}
	if server == nil {
		return errors.Wrapf(provisioners.ErrInstanceNotFound, "Hetzner instance '%s'", instanceID)
	}
	action, _, err := hz.client.Volume.Attach(ctx, volume, server)
	if err != nil {
		return errors.Wrapf(err, "Failed to attach Hetzner volume '%s' to instance '%s'", volumeID, instanceID)
	}
	return hz.waitForActions(ctx, action)
}

func (hz *hetzner) DettachVolume(volumeID string, instanceID string, location string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	volume, err := hz.getVolume(ctx, volumeID)
	if err != nil {
		return err
	}
	if volume == nil {
		return errors.Wrapf(provisioners.ErrVolumeNotFound, "Hetzner volume '%s'", volumeID)
	}
	action, _, err := hz.client.Volume.Detach(ctx, volume)
	if err != nil {
		return errors.Wrapf(err, "Failed to detach Hetzner volume '%s'", volumeID)
	}
	return hz.waitForActions(ctx, action)
}

func (hz *hetzner) getImages(protosOnly bool) (map[string]provisioners.ImageInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var (
		images []*hcloud.Image
		err    error
	)
	if protosOnly {
		images, err = hz.listProtosHcloudImages(ctx)
	} else {
		images, err = hz.client.Image.AllWithOpts(ctx, hcloud.ImageListOpts{
			Type:              []hcloud.ImageType{hcloud.ImageTypeSnapshot},
			IncludeDeprecated: true,
		})
	}
	if err != nil {
		return nil, errors.Wrap(err, "Failed to retrieve account images from Hetzner")
	}

	result := map[string]provisioners.ImageInfo{}
	for _, image := range images {
		if image == nil {
			continue
		}
		if image.Status != hcloud.ImageStatusAvailable {
			continue
		}
		info, isProtosImage := hetznerProtosImageInfo(image)
		if protosOnly {
			if !isProtosImage {
				continue
			}
		} else if !isProtosImage {
			info = provisioners.ImageInfo{
				ID:       strconv.FormatInt(image.ID, 10),
				Name:     firstNonEmpty(image.Description, image.Name, strconv.FormatInt(image.ID, 10)),
				Location: image.Labels[hetznerLabelImageLocation],
			}
		}
		result[strconv.FormatInt(image.ID, 10)] = info
	}
	return result, nil
}

func (hz *hetzner) listProtosHcloudImages(ctx context.Context) ([]*hcloud.Image, error) {
	images, err := hz.client.Image.AllWithOpts(ctx, hcloud.ImageListOpts{
		Type:              []hcloud.ImageType{hcloud.ImageTypeSnapshot},
		IncludeDeprecated: true,
	})
	if err != nil {
		return nil, err
	}
	filtered := make([]*hcloud.Image, 0, len(images))
	for _, image := range images {
		if image == nil {
			continue
		}
		if image.Labels[hetznerLabelImage] == "true" || strings.HasPrefix(image.Description, "protos-") {
			filtered = append(filtered, image)
		}
	}
	return filtered, nil
}

func (hz *hetzner) createImageUploadServerForArch(location string, arch hcloud.Architecture) (*pcrypto.Key, *hcloud.SSHKey, *hcloud.Server, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if arch == "" {
		arch = hcloud.ArchitectureX86
	}

	key, err := hz.sm.GenerateKey()
	if err != nil {
		return nil, nil, nil, err
	}
	pubKey := strings.TrimSuffix(key.AuthorizedKey(), "\n") + " root@protos.io"

	sshKey, err := hz.createSSHKey(ctx, hetznerUploadSSHKeyName, pubKey, map[string]string{
		hetznerLabelManaged:   "true",
		hetznerLabelTemporary: "true",
	})
	if err != nil {
		return nil, nil, nil, err
	}

	var server *hcloud.Server
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			hz.cleanImageUploadServer(server)
			hz.cleanImageSSHKey(sshKey)
		}
	}()

	serverType, err := hz.selectUploadServerTypeForArch(ctx, location, arch)
	if err != nil {
		return nil, nil, nil, err
	}
	baseImage, _, err := hz.client.Image.GetForArchitecture(ctx, hetznerUploadBaseImageName, arch)
	if err != nil {
		return nil, nil, nil, errors.Wrapf(err, "Failed to retrieve Hetzner image '%s' (%s)", hetznerUploadBaseImageName, arch)
	}
	serverLocation, _, err := hz.client.Location.Get(ctx, location)
	if err != nil {
		return nil, nil, nil, errors.Wrapf(err, "Failed to retrieve Hetzner location '%s'", location)
	}
	if baseImage == nil || serverLocation == nil {
		return nil, nil, nil, errors.New("Failed to resolve Hetzner upload server inputs")
	}

	startAfterCreate := false
	serverName := fmt.Sprintf("%s-%d", hetznerUploadServerName, time.Now().Unix())
	log.Infof("Creating Hetzner image upload server '%s'", serverName)
	result, _, err := hz.client.Server.Create(ctx, hcloud.ServerCreateOpts{
		Name:             serverName,
		ServerType:       serverType,
		Image:            baseImage,
		SSHKeys:          []*hcloud.SSHKey{sshKey},
		Location:         serverLocation,
		StartAfterCreate: &startAfterCreate,
		Labels: map[string]string{
			hetznerLabelManaged:   "true",
			hetznerLabelTemporary: "true",
		},
	})
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed to create Hetzner image upload server")
	}
	server = result.Server
	if err := hz.waitForActions(ctx, actionutil.AppendNext(result.Action, result.NextActions)...); err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed waiting for Hetzner image upload server creation")
	}

	server, _, err = hz.client.Server.GetByID(ctx, server.ID)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed to refresh Hetzner image upload server")
	}

	log.Infof("Enabling rescue mode for Hetzner image upload server '%s'", server.Name)
	rescue, _, err := hz.client.Server.EnableRescue(ctx, server, hcloud.ServerEnableRescueOpts{
		Type:    hcloud.ServerRescueTypeLinux64,
		SSHKeys: []*hcloud.SSHKey{sshKey},
	})
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed to enable Hetzner rescue mode")
	}
	if err := hz.waitForActions(ctx, rescue.Action); err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed waiting for Hetzner rescue mode")
	}

	log.Infof("Starting Hetzner image upload server '%s' in rescue mode", server.Name)
	action, _, err := hz.client.Server.Poweron(ctx, server)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed to start Hetzner image upload server")
	}
	if err := hz.waitForActions(ctx, action); err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed waiting for Hetzner image upload server start")
	}
	server, _, err = hz.client.Server.GetByID(ctx, server.ID)
	if err != nil {
		return nil, nil, nil, errors.Wrap(err, "Failed to refresh Hetzner image upload server")
	}
	log.Infof("Hetzner image upload server '%s' is reachable at '%s'", server.Name, hetznerServerPublicIP(server))

	cleanupOnError = false
	return key, sshKey, server, nil
}

func (hz *hetzner) selectUploadServerTypeForArch(ctx context.Context, location string, arch hcloud.Architecture) (*hcloud.ServerType, error) {
	serverTypes, err := hz.client.ServerType.All(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "Failed to retrieve Hetzner server types")
	}
	return selectHetznerUploadServerTypeForArch(serverTypes, location, arch)
}

func selectHetznerUploadServerType(serverTypes []*hcloud.ServerType, location string) (*hcloud.ServerType, error) {
	return selectHetznerUploadServerTypeForArch(serverTypes, location, hcloud.ArchitectureX86)
}

func selectHetznerUploadServerTypeForArch(serverTypes []*hcloud.ServerType, location string, arch hcloud.Architecture) (*hcloud.ServerType, error) {
	if arch == "" {
		arch = hcloud.ArchitectureX86
	}
	candidates := make([]*hcloud.ServerType, 0, len(serverTypes))
	for _, serverType := range serverTypes {
		if serverType == nil {
			continue
		}
		if serverType.Architecture != arch {
			continue
		}
		if !hetznerServerTypeAvailableIn(serverType, location) {
			continue
		}
		candidates = append(candidates, serverType)
	}
	sort.Slice(candidates, func(i int, j int) bool {
		if candidates[i].Disk != candidates[j].Disk {
			return candidates[i].Disk < candidates[j].Disk
		}
		iPrice := hetznerMonthlyPrice(candidates[i], location)
		jPrice := hetznerMonthlyPrice(candidates[j], location)
		if iPrice != jPrice {
			return iPrice < jPrice
		}
		if candidates[i].Memory != candidates[j].Memory {
			return candidates[i].Memory < candidates[j].Memory
		}
		return candidates[i].Name < candidates[j].Name
	})
	if len(candidates) == 0 {
		return nil, errors.Errorf("No available %s Hetzner server type found in location '%s'", arch, location)
	}
	selected := candidates[0]
	if selected.Disk > hetznerUploadTargetDiskGB {
		return nil, errors.Errorf("No Hetzner upload server type with <= %d GB disk is available in location '%s'; smallest available %s type is '%s' with %d GB disk, which would create an oversized snapshot", hetznerUploadTargetDiskGB, location, arch, selected.Name, selected.Disk)
	}
	log.Infof("Using Hetzner upload server type '%s' (%s) in '%s' with %d GB disk", selected.Name, arch, location, selected.Disk)
	return selected, nil
}

func (hz *hetzner) connectImageUploadServer(server *hcloud.Server, key *pcrypto.Key) (*ssh.Client, error) {
	publicIP := hetznerServerPublicIP(server)
	log.Infof("Waiting for SSH service to be reachable at '%s'", publicIP+":22")
	if err := util.WaitForPort(publicIP, "22", 30); err != nil {
		return nil, err
	}
	log.Info("Trying to connect to Hetzner rescue server over SSH")
	sshClient, err := pcrypto.NewConnectionWithHostKeyCallback(publicIP, "root", key.SSHAuth(), 10, pcrypto.EphemeralTrustOnFirstUseHostKeyCallback())
	if err != nil {
		return nil, err
	}
	log.Info("SSH connection initiated")
	return sshClient, nil
}

func (hz *hetzner) snapshotImageServer(server *hcloud.Server, names provisioners.ProtosCloudImageNames, location string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	if err := hz.poweroffServer(ctx, server); err != nil {
		return "", err
	}

	description := names.ImageName
	log.Infof("Creating Hetzner snapshot image '%s'", description)
	result, _, err := hz.client.Server.CreateImage(ctx, server, &hcloud.ServerCreateImageOpts{
		Type:        hcloud.ImageTypeSnapshot,
		Description: &description,
		Labels: map[string]string{
			hetznerLabelManaged:       "true",
			hetznerLabelImage:         "true",
			hetznerLabelImageName:     names.LogicalName,
			hetznerLabelImageLocation: location,
			hetznerLabelImageCreated:  names.DateSuffix,
		},
	})
	if err != nil {
		return "", errors.Wrap(err, "Failed to create Hetzner snapshot image")
	}
	if err := hz.waitForActions(ctx, result.Action); err != nil {
		return "", errors.Wrap(err, "Failed waiting for Hetzner snapshot image")
	}
	log.Infof("Protos image '%s' created as Hetzner snapshot '%d'", description, result.Image.ID)
	return strconv.FormatInt(result.Image.ID, 10), nil
}

func (hz *hetzner) poweroffServer(ctx context.Context, server *hcloud.Server) error {
	refreshed, _, err := hz.client.Server.GetByID(ctx, server.ID)
	if err != nil {
		return errors.Wrap(err, "Failed to refresh Hetzner server")
	}
	if refreshed == nil || refreshed.Status == hcloud.ServerStatusOff {
		return nil
	}
	log.Infof("Powering off Hetzner server '%s' (%d)", refreshed.Name, refreshed.ID)
	action, _, err := hz.client.Server.Poweroff(ctx, refreshed)
	if err != nil {
		return errors.Wrap(err, "Failed to power off Hetzner server")
	}
	return hz.waitForActions(ctx, action)
}

func (hz *hetzner) cleanImageUploadServer(server *hcloud.Server) {
	if server == nil || server.ID == 0 || hz.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := hz.poweroffServer(ctx, server); err != nil {
		log.Warnf("Failed to stop Hetzner image upload server '%s': %s", server.Name, err.Error())
	}
	if _, _, err := hz.client.Server.DeleteWithResult(ctx, server); err != nil {
		log.Warnf("Failed to delete Hetzner image upload server '%s': %s", server.Name, err.Error())
		return
	}
	log.Infof("Deleted Hetzner image upload server '%s' (%d)", server.Name, server.ID)
}

func (hz *hetzner) cleanImageSSHKey(sshKey *hcloud.SSHKey) {
	if sshKey == nil || sshKey.ID == 0 || hz.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := hz.client.SSHKey.Delete(ctx, sshKey); err != nil {
		log.Warnf("Failed to delete Hetzner image upload key '%s': %s", sshKey.Name, err.Error())
		return
	}
	log.Infof("Deleted Hetzner SSH key '%s'", sshKey.Name)
}

func (hz *hetzner) createSSHKey(ctx context.Context, name string, pubKey string, labels map[string]string) (*hcloud.SSHKey, error) {
	if err := hz.deleteSSHKeysByName(ctx, name); err != nil {
		return nil, err
	}
	pubKey = strings.TrimSpace(pubKey)
	sshKey, _, err := hz.client.SSHKey.Create(ctx, hcloud.SSHKeyCreateOpts{
		Name:      name,
		PublicKey: pubKey,
		Labels:    labels,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "Failed to create Hetzner SSH key '%s'", name)
	}
	return sshKey, nil
}

func (hz *hetzner) deleteSSHKeysByName(ctx context.Context, name string) error {
	keys, _, err := hz.client.SSHKey.List(ctx, hcloud.SSHKeyListOpts{Name: name})
	if err != nil {
		return errors.Wrap(err, "Failed to list Hetzner SSH keys")
	}
	for _, key := range keys {
		if key.Name != name {
			continue
		}
		if _, err := hz.client.SSHKey.Delete(ctx, key); err != nil {
			return errors.Wrapf(err, "Failed to delete Hetzner SSH key '%s'", name)
		}
	}
	return nil
}

func (hz *hetzner) getServer(ctx context.Context, idOrName string) (*hcloud.Server, error) {
	server, _, err := hz.client.Server.Get(ctx, idOrName)
	if err != nil {
		return nil, errors.Wrapf(err, "Failed to retrieve Hetzner instance '%s'", idOrName)
	}
	return server, nil
}

func (hz *hetzner) getImageForArch(ctx context.Context, idOrName string, arch hcloud.Architecture) (*hcloud.Image, error) {
	if numericID, err := strconv.ParseInt(strings.TrimSpace(idOrName), 10, 64); err == nil {
		image, _, err := hz.client.Image.GetByID(ctx, numericID)
		if err != nil {
			return nil, errors.Wrapf(err, "Failed to retrieve Hetzner image '%s'", idOrName)
		}
		if image == nil {
			return nil, errors.Errorf("Hetzner image '%s' not found", idOrName)
		}
		return image, nil
	}
	if arch == "" {
		arch = hcloud.ArchitectureX86
	}
	image, _, err := hz.client.Image.GetForArchitecture(ctx, idOrName, arch)
	if err != nil {
		return nil, errors.Wrapf(err, "Failed to retrieve Hetzner image '%s' (%s)", idOrName, arch)
	}
	if image == nil {
		return nil, errors.Errorf("Hetzner image '%s' (%s) not found", idOrName, arch)
	}
	return image, nil
}

func (hz *hetzner) getVolume(ctx context.Context, idOrName string) (*hcloud.Volume, error) {
	volume, _, err := hz.client.Volume.Get(ctx, idOrName)
	if err != nil {
		return nil, errors.Wrapf(err, "Failed to retrieve Hetzner volume '%s'", idOrName)
	}
	return volume, nil
}

func (hz *hetzner) waitForActions(ctx context.Context, actions ...*hcloud.Action) error {
	filtered := make([]*hcloud.Action, 0, len(actions))
	for _, action := range actions {
		if action != nil {
			filtered = append(filtered, action)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return hz.client.Action.WaitFor(ctx, filtered...)
}

func transformStatus(status hcloud.ServerStatus) string {
	switch status {
	case hcloud.ServerStatusRunning:
		return provisioners.ServerStateRunning
	case hcloud.ServerStatusOff:
		return provisioners.ServerStateStopped
	case hcloud.ServerStatusStarting, hcloud.ServerStatusStopping, hcloud.ServerStatusInitializing:
		return provisioners.ServerStateChanging
	default:
		return provisioners.ServerStateOther
	}
}

func hetznerServerTypeAvailableIn(serverType *hcloud.ServerType, location string) bool {
	for _, serverLocation := range serverType.Locations {
		if serverLocation.Location != nil && serverLocation.Location.Name == location {
			return serverLocation.Available
		}
	}
	return false
}

func hetznerIncludedTrafficGiB(serverType *hcloud.ServerType, location string) uint32 {
	for _, pricing := range serverType.Pricings {
		if pricing.Location != nil && pricing.Location.Name == location {
			return uint32(pricing.IncludedTraffic / 1024 / 1024 / 1024)
		}
	}
	return 0
}

func hetznerMonthlyPrice(serverType *hcloud.ServerType, location string) float32 {
	for _, pricing := range serverType.Pricings {
		if pricing.Location == nil || pricing.Location.Name != location {
			continue
		}
		value, err := strconv.ParseFloat(pricing.Monthly.Net, 32)
		if err != nil {
			return 0
		}
		return float32(value)
	}
	return 0
}

func hetznerServerPublicIP(server *hcloud.Server) string {
	if server == nil {
		return ""
	}
	if !server.PublicNet.IPv4.IsUnspecified() {
		return server.PublicNet.IPv4.IP.String()
	}
	if !server.PublicNet.IPv6.IsUnspecified() {
		return server.PublicNet.IPv6.IP.String()
	}
	return ""
}

func hetznerProtosImageInfo(image *hcloud.Image) (provisioners.ImageInfo, bool) {
	if image == nil {
		return provisioners.ImageInfo{}, false
	}
	id := strconv.FormatInt(image.ID, 10)
	if logicalName, _, ok := provisioners.ParseProtosCloudObjectName(image.Description); ok {
		return provisioners.ProtosCloudImageInfo(id, image.Description, image.Labels[hetznerLabelImageLocation], logicalName), true
	}
	if name := strings.TrimSpace(image.Labels[hetznerLabelImageName]); name != "" {
		displayName := firstNonEmpty(image.Description, "protos-"+name)
		return provisioners.ProtosCloudImageInfo(id, displayName, image.Labels[hetznerLabelImageLocation], name), true
	}
	if strings.HasPrefix(image.Description, "protos-") {
		return provisioners.ProtosCloudImageInfo(id, image.Description, image.Labels[hetznerLabelImageLocation], strings.TrimPrefix(image.Description, "protos-")), true
	}
	return provisioners.ImageInfo{}, false
}

func fileSHA256AndSize(path string) (string, int64, error) {
	fd, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer fd.Close()

	h := sha256.New()
	n, err := io.Copy(h, fd)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// detectHetznerImageArchitecture inspects the UEFI FAT32 ESP header of a local
// unified Protos OS .raw image for BOOTAA64.EFI vs BOOTX64.EFI, falling back to
// filename/name hints and defaulting to x86.
func detectHetznerImageArchitecture(imagePath string, hint string) hcloud.Architecture {
	if strings.TrimSpace(imagePath) != "" {
		if f, err := os.Open(imagePath); err == nil {
			buf := make([]byte, 16*1024*1024)
			n, _ := io.ReadFull(f, buf)
			_ = f.Close()
			if n > 0 {
				chunk := buf[:n]
				hasAA64 := bytes.Contains(chunk, []byte("BOOTAA64EFI"))
				hasX64 := bytes.Contains(chunk, []byte("BOOTX64 EFI"))
				if hasAA64 && !hasX64 {
					return hcloud.ArchitectureARM
				}
				if hasX64 && !hasAA64 {
					return hcloud.ArchitectureX86
				}
			}
		}
	}
	lower := strings.ToLower(imagePath + " " + hint)
	if strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64") {
		return hcloud.ArchitectureARM
	}
	return hcloud.ArchitectureX86
}

// streamLocalImageToRemoteDisk streams a local raw GPT image gzip-compressed
// directly into the Hetzner rescue server's primary block device (avoiding /tmp
// RAM tmpfs exhaustion on small rescue servers), verifies the written bytes
// against expectedSHA256, and relocates the backup GPT header with sgdisk.
func streamLocalImageToRemoteDisk(
	ctx context.Context,
	sshClient *ssh.Client,
	imagePath string,
	imageSize int64,
	expectedSHA256 string,
	progress provisioners.UploadProgressFunc,
) error {
	fd, err := os.Open(imagePath)
	if err != nil {
		return err
	}
	defer fd.Close()

	session, err := sshClient.NewSession()
	if err != nil {
		return errors.Wrap(err, "open SSH session for streaming disk write")
	}
	defer session.Close()

	remoteCmd := fmt.Sprintf(`set -euo pipefail
disk=$(lsblk -dpno NAME,TYPE | awk '$2=="disk" && $1 !~ /loop|ram/ { print $1; exit }')
if [ -z "$disk" ]; then
  echo "No target disk found" >&2
  exit 1
fi
echo "Streaming compressed Protos image directly to $disk"
gzip -dc | dd of="$disk" bs=16M iflag=fullblock conv=fsync status=none
sync
actual=$(head -c %d "$disk" | sha256sum | awk '{print $1}')
if [ "$actual" != %s ]; then
  echo "disk sha256 mismatch: got $actual want %s" >&2
  exit 1
fi
if command -v sgdisk >/dev/null 2>&1; then
  sgdisk -e "$disk" >/dev/null 2>&1 || true
fi
sync
echo "Verified $disk ($actual)"
`, imageSize, shellQuote(expectedSHA256), expectedSHA256)

	stdinPipe, err := session.StdinPipe()
	if err != nil {
		return errors.Wrap(err, "open SSH stdin pipe")
	}
	var outBuf bytes.Buffer
	session.Stdout = &outBuf
	session.Stderr = &outBuf

	if err := session.Start(remoteCmd); err != nil {
		return errors.Wrap(err, "start remote disk stream command")
	}

	streamDone := make(chan error, 1)
	go func() {
		gz, gzErr := gzip.NewWriterLevel(stdinPipe, gzip.BestSpeed)
		if gzErr != nil {
			_ = stdinPipe.Close()
			streamDone <- gzErr
			return
		}
		var reader io.Reader = fd
		if progress != nil {
			reader = provisioners.NewUploadProgressReader(fd, imageSize, "stream", progress)
		}
		_, copyErr := io.Copy(gz, reader)
		closeGzErr := gz.Close()
		closeInErr := stdinPipe.Close()
		if copyErr != nil {
			streamDone <- copyErr
			return
		}
		if closeGzErr != nil {
			streamDone <- closeGzErr
			return
		}
		streamDone <- closeInErr
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- session.Wait()
	}()

	var copyErr, waitErr error
	select {
	case <-ctx.Done():
		_ = session.Close()
		return ctx.Err()
	case copyErr = <-streamDone:
		select {
		case <-ctx.Done():
			_ = session.Close()
			return ctx.Err()
		case waitErr = <-waitDone:
		}
	case waitErr = <-waitDone:
		copyErr = <-streamDone
	}

	if waitErr != nil {
		log.Errorf("Streaming Hetzner image write failed: %s", strings.TrimSpace(outBuf.String()))
		return errors.Wrapf(waitErr, "stream image to Hetzner disk (%s)", strings.TrimSpace(outBuf.String()))
	}
	if copyErr != nil {
		return errors.Wrap(copyErr, "stream gzipped image over SSH")
	}
	log.Infof("Hetzner rescue disk write complete: %s", strings.TrimSpace(outBuf.String()))
	return nil
}

func verifyRemoteDigest(sshClient *ssh.Client, remoteImage string, expectedHash string) error {
	log.Info("Checking image integrity")
	cmdString := fmt.Sprintf("openssl dgst -r -sha256 %s | awk '{ print $1 }' | { read digest; if [ \"$digest\" = %s ]; then true; else echo \"digest $digest does not match expected %s\"; false; fi }",
		shellQuote(remoteImage), shellQuote(expectedHash), shellQuote(expectedHash))
	out, err := pcrypto.ExecuteCommand(cmdString, sshClient)
	if err != nil {
		log.Errorf("Image integrity check failed: %s: %s", out, err.Error())
		return errors.New("image integrity check failed")
	}
	return nil
}

func writeRemoteImageToDisk(sshClient *ssh.Client, remoteImage string) error {
	log.Info("Writing Protos image to Hetzner server disk")
	cmdString := fmt.Sprintf(`set -eu
disk=$(lsblk -dpno NAME,TYPE | awk '$2=="disk" && $1 !~ /loop|ram/ { print $1; exit }')
if [ -z "$disk" ]; then
  echo "No target disk found" >&2
  exit 1
fi
echo "Writing %s to $disk"
dd if=%s of="$disk" bs=16M conv=fsync status=none
if command -v sgdisk >/dev/null 2>&1; then
  sgdisk -e "$disk" >/dev/null 2>&1 || true
fi
sync
`, shellQuote(remoteImage), shellQuote(remoteImage))
	out, err := pcrypto.ExecuteCommand(cmdString, sshClient)
	if err != nil {
		log.Errorf("Error while writing image to server disk: %s", out)
		return errors.New("error while writing image to server disk")
	}
	return nil
}

func volumeSizeGiB(sizeMiB int) int {
	if sizeMiB <= 0 {
		return 10
	}
	sizeGiB := (sizeMiB + 1023) / 1024
	if sizeGiB < 10 {
		return 10
	}
	return sizeGiB
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func sanitizeRemoteName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "protos-image"
	}
	replacer := strings.NewReplacer("/", "-", "\\", "-", " ", "-", "'", "-", "\"", "-")
	return replacer.Replace(name)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func hetznerInitUserData(originPublicKey string) (string, error) {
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
