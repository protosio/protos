package hostinit

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// BootstrapMetadata is the strictly typed configuration parsed from cloud IMDS
// or NoCloud/CD-ROM metadata. Shell script execution is intentionally disallowed.
type BootstrapMetadata struct {
	Hostname            string           `json:"hostname,omitempty" yaml:"hostname,omitempty"`
	PublicIPv4          string           `json:"public_ipv4,omitempty" yaml:"public_ipv4,omitempty"`
	InstanceID          string           `json:"instance_id,omitempty" yaml:"instance_id,omitempty"`
	InitOriginPublicKey string           `json:"init_origin_public_key,omitempty" yaml:"init_origin_public_key,omitempty"`
	Network             *StaticNetConfig `json:"network,omitempty" yaml:"network,omitempty"`
}

// StaticNetConfig describes optional static IPv4/IPv6 network configuration from metadata.
type StaticNetConfig struct {
	Interface string   `json:"interface,omitempty" yaml:"interface,omitempty"`
	Address   string   `json:"address,omitempty" yaml:"address,omitempty"` // CIDR, e.g. 192.168.64.20/24
	Gateway   string   `json:"gateway,omitempty" yaml:"gateway,omitempty"`
	DNS       []string `json:"dns,omitempty" yaml:"dns,omitempty"`
}

// ParseTypedUserData parses strictly typed JSON or YAML userdata into BootstrapMetadata.
// Shell scripts (#!...) are explicitly rejected for security.
func ParseTypedUserData(raw []byte) (BootstrapMetadata, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return BootstrapMetadata{}, nil
	}
	if strings.HasPrefix(trimmed, "#!") {
		return BootstrapMetadata{}, fmt.Errorf("shell script userdata is forbidden on Protos OS; provide typed JSON/YAML")
	}

	// Support both flat BootstrapMetadata and nested {"protos": {...}} envelopes
	// (matching existing Scaleway/local_macos metadata structure).
	var envelope struct {
		BootstrapMetadata `yaml:",inline"`
		Protos            *struct {
			InitOriginPublicKey string `json:"init_origin_public_key" yaml:"init_origin_public_key"`
			Network             *struct {
				Interface string `json:"interface" yaml:"interface"`
				Address   string `json:"address" yaml:"address"`
				Gateway   string `json:"gateway" yaml:"gateway"`
				DNS       any    `json:"dns" yaml:"dns"`
			} `json:"network" yaml:"network"`
		} `json:"protos" yaml:"protos"`
	}

	// Try JSON first, then YAML.
	if err := json.Unmarshal([]byte(trimmed), &envelope); err != nil {
		if yamlErr := yaml.Unmarshal([]byte(trimmed), &envelope); yamlErr != nil {
			return BootstrapMetadata{}, fmt.Errorf("parse typed userdata (json: %v; yaml: %v)", err, yamlErr)
		}
	}

	meta := envelope.BootstrapMetadata
	if envelope.Protos != nil {
		if meta.InitOriginPublicKey == "" {
			meta.InitOriginPublicKey = strings.TrimSpace(envelope.Protos.InitOriginPublicKey)
		}
		if meta.Network == nil && envelope.Protos.Network != nil {
			netCfg := &StaticNetConfig{
				Interface: strings.TrimSpace(envelope.Protos.Network.Interface),
				Address:   strings.TrimSpace(envelope.Protos.Network.Address),
				Gateway:   strings.TrimSpace(envelope.Protos.Network.Gateway),
			}
			switch v := envelope.Protos.Network.DNS.(type) {
			case string:
				netCfg.DNS = strings.Fields(v)
			case []any:
				for _, item := range v {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						netCfg.DNS = append(netCfg.DNS, strings.TrimSpace(s))
					}
				}
			}
			if netCfg.Address != "" {
				meta.Network = netCfg
			}
		}
	}
	meta.InitOriginPublicKey = strings.TrimSpace(meta.InitOriginPublicKey)
	return meta, nil
}

// ParseScalewayConf parses the JSON document returned by Scaleway's metadata
// endpoint (http://169.254.42.42/conf?format=json).
func ParseScalewayConf(raw []byte) (hostname, instanceID, publicIPv4 string) {
	var conf struct {
		ID       string `json:"id"`
		Hostname string `json:"hostname"`
		PublicIP *struct {
			Address string `json:"address"`
		} `json:"public_ip"`
		PublicIPs []struct {
			Address string `json:"address"`
			Family  string `json:"family"`
		} `json:"public_ips"`
	}
	if err := json.Unmarshal(raw, &conf); err != nil {
		return "", "", ""
	}
	hostname = strings.TrimSpace(conf.Hostname)
	instanceID = strings.TrimSpace(conf.ID)
	for _, pip := range conf.PublicIPs {
		addr := strings.TrimSpace(pip.Address)
		if addr != "" && (pip.Family == "" || pip.Family == "inet") {
			publicIPv4 = addr
			break
		}
	}
	if publicIPv4 == "" && conf.PublicIP != nil {
		publicIPv4 = strings.TrimSpace(conf.PublicIP.Address)
	}
	return hostname, instanceID, publicIPv4
}
