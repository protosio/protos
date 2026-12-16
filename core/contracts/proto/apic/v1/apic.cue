package apicv1

#InitRequest: {
	username?:     string
	name?:         string
	organisation?: string
}
#InitResponse: {}

#UserDevice: {
	id?:                   string
	name?:                 string
	public_key?:           string
	public_key_wireguard?: string
}
// PersonDevice is one device of a person, and whether it is online now: its
// peer exchanges writes with this device, or it is this device.
#PersonDevice: {
	id?:          string
	name?:        string
	peer_id?:     string
	online?:      bool
	this_device?: bool
}
#Person: {
	id?:       string
	username?: string
	name?:     string
	// you is the person this device belongs to.
	you?:      bool
	disabled?: bool
	devices?: [...#PersonDevice]
	devices_online?: int32
}
#ListPeopleRequest: {}
#ListPeopleResponse: people?: [...#Person]
#GetUserDevicesRequest: {}
#GetUserDevicesResponse: devices?: [...#UserDevice]
#GetUserInfoRequest: {}
#GetUserInfoResponse: {
	username?:          string
	name?:              string
	is_admin?:          bool
	organisation_id?:   string
	organisation_name?: string
}
#Organisation: {
	id?:         string
	name?:       string
	created_at?: string
}
#ListOrganisationsRequest: {}
#ListOrganisationsResponse: organisations?: [...#Organisation]
#StartDeviceInviteRequest: {
	organisation_id?: string
	channel?:         string
	join_mode?:       string
	username?:        string
}
#StartDeviceInviteResponse: {
	invite_id?:         string
	expires_at_unix?:   int64
	advertise_name?:    string
	advertise_service?: string
	channel?:           string
	verification_code?: string
	join_mode?:         string
}
// StopDeviceInvite withdraws an active invite before it expires, so nearby
// devices stop seeing it.
#StopDeviceInviteRequest: {
	invite_id?: string
	channel?:   string
}
#StopDeviceInviteResponse: stopped?: bool
#NearbyOrganisation: {
	organisation_id?:   string
	organisation_name?: string
	device_name?:       string
	peer_id?:           string
	invite_id?:         string
	channel?:           string
	join_mode?:         string
}
#ListNearbyOrganisationsRequest: {
	channel?: string
	// join_mode keeps only invites that accept this kind of join (new_user or
	// new_device). Empty or "any" keeps every invite.
	join_mode?: string
}
#ListNearbyOrganisationsResponse: organisations?: [...#NearbyOrganisation]
#JoinOrganisationRequest: {
	organisation_id?:   string
	peer_id?:           string
	invite_id?:         string
	username?:          string
	name?:              string
	channel?:           string
	verification_code?: string
	join_mode?:         string
}
#JoinOrganisationResponse: {}
#GetLocalSSHKeyRequest: {}
#GetLocalSSHKeyResponse: {
	public?:  string
	private?: string
}

// WriteConfirmation reports the strongest boundary observed for the exact
// accepted mutation. other_peer_available proves retention by another peer;
// it does not imply checkpoint application, canonical acceptance, or quorum.
#WriteConfirmation: {
	stage?:                    "no_change" | "local_accepted" | "other_peer_available"
	event_id?:                 string
	published_root_hash?:       string
	required_other_peers?:     int
	confirmed_other_peers?:    int
	// A pending availability proof is still an accepted mutation. Clients must
	// observe the receipt instead of replaying the write.
	availability_pending?: bool
	// Identifies how eligible peers were selected for the observation.
	candidate_scope?: "current_logical_peers" | "explicit_peer_ids"
	// Current topology candidates, not receipt evidence.
	eligible_peer_ids?: [...string]
	// A weak local-only outcome; this never proves other-peer availability.
	no_current_eligible_peers?: bool
	// Stable machine-readable status reason. Diagnostic prose stays internal.
	reason_code?: "" | "receipt_not_locally_live" | "receipt_not_locally_root_ready" | "no_current_eligible_peers" | "insufficient_current_eligible_peers" | "insufficient_other_peer_receipts"
}

#App: {
	id?:            string
	name?:          string
	version?:       string
	status?:        string
	instance_name?: string
	ip?:            string
	installer?:     string
	persistence?:   bool
	// runtime_status is what the app's machine reports; desired_status what
	// the organisation asked for.
	runtime_status?: string
	desired_status?: string
	// url is where this device opens the app over the mesh.
	url?: string
	// reachable says whether this device can reach the app now, and
	// reachability says why in words.
	reachable?:    bool
	reachability?: string
	// web_port is the port the app serves its interface on.
	web_port?: int32
	// phase is the app's lifecycle in one word: installing, starting,
	// running, stopping, stopped, failed or unknown. It compares what the
	// organisation asked for with what the machine reports.
	phase?: "installing" | "starting" | "running" | "stopping" | "stopped" | "failed" | "unknown"
	space_id?:     string
	app_mode?:     string
	catalog_id?:   string
	manifest_cue?: string
}
#GetAppsRequest: {}
#GetAppsResponse: apps?: [...#App]
#CreateAppRequest: {
	name?:         string
	installer_id?: string
	instance_id?:  string
	persistence?:  bool
	// web_port defaults to 80.
	web_port?:     int32
	space_id?:     string
	app_mode?:     string
	catalog_id?:   string
	manifest_cue?: string
}
#CreateAppResponse: {
	id?:            string
	confirmation?: #WriteConfirmation
}
#StartAppRequest: name?: string
#StartAppResponse: confirmation?: #WriteConfirmation
#StopAppRequest: name?: string
#StopAppResponse: confirmation?: #WriteConfirmation
#RemoveAppRequest: name?: string
#RemoveAppResponse: confirmation?: #WriteConfirmation
#GetAppLogsRequest: name?:  string
#GetAppLogsResponse: logs?: bytes

#ProvisionerMachineSpec: {
	cores?:                  int
	memory?:                 int
	default_storage?:        int
	bandwidth?:              int
	included_data_transfer?: int
	baremetal?:              bool
	price_monthly?:          number
}
#ProvisionerType: {
	name?: string
	authentication_fields?: [...string]
}
#Provisioner: {
	name?: string
	type?: #ProvisionerType
	supported_locations?: [...string]
	supported_machines?: [string]: #ProvisionerMachineSpec
}
#GetSupportedProvisionersRequest: {}
#GetSupportedProvisionersResponse: provisioner_types?: [...#ProvisionerType]
#GetProvisionersRequest: {}
#GetProvisionersResponse: provisioners?: [...#Provisioner]
#GetProvisionerRequest: name?:         string
#GetProvisionerResponse: provisioner?: #Provisioner
#AddProvisionerRequest: {
	name?: string
	type?: string
	credentials?: [string]: string
}
#AddProvisionerResponse: {}
#RemoveProvisionerRequest: name?: string
#RemoveProvisionerResponse: {}

#CloudInstance: {
	name?:                 string
	public_ip?:            string
	internal_ip?:          string
	cloud_name?:           string
	cloud_type?:           string
	vm_id?:                string
	location?:             string
	public_key?:           string
	public_key_wireguard?: string
	protos_version?:       string
	status?:               string
	architecture?:         string
	peers?: [string]: string
	provider_status?:        string
	admin_api_reachability?: string
	replication_routed?:     bool
	admin_last_error?:       string
	admin_last_seen?:        string
	peer_id?:                string
	desired_os_version?:     string
	os_release_url?:         string
}
#GetInstancesRequest: {}
#GetInstancesResponse: instances?: [...#CloudInstance]
#GetInstanceRequest: name?:      string
#GetInstanceResponse: instance?: #CloudInstance
#InstanceDeployFieldOption: {
	value?:       string
	label?:       string
	description?: string
}
#InstanceDeployField: {
	name?:     string
	label?:    string
	kind?:     string
	required?: bool
	visible?:  bool
	value?:    string
	helper?:   string
	options?: [...#InstanceDeployFieldOption]
}
#GetInstanceDeployOptionsRequest: {
	provisioner?: string
	location?:    string
}
#GetInstanceDeployOptionsResponse: fields?: [...#InstanceDeployField]
#DeployInstanceRequest: {
	name?:           string
	cloud_name?:     string
	cloud_location?: string
	machine_type?:   string
	protos_version?: string
	dev_img?:        string
}
#DeployInstanceResponse: {
	instance?:     #CloudInstance
	confirmation?: #WriteConfirmation
	task_id?:      string
}
#RemoveInstanceRequest: {
	name?:       string
	local_only?: bool
}
#RemoveInstanceResponse: task_id?: string
#StartInstanceRequest: name?:      string
#StartInstanceResponse: {
	task_id?:      string
	confirmation?: #WriteConfirmation
}
#StopInstanceRequest: name?:       string
#StopInstanceResponse: {
	task_id?:      string
	confirmation?: #WriteConfirmation
}
#GetInstanceKeyRequest: name?:     string
#GetInstanceKeyResponse: key?:     string
#GetInstanceLogsRequest: name?:    string
#GetInstanceLogsResponse: logs?:   string
#InitInstanceRequest: {
	name?: string
	ip?:   string
}
#InitInstanceResponse: {}
#UpdateInstanceRequest: {
	id?: string
	ip?: string
}
#UpdateInstanceResponse: {}

#GetNetworkStateRequest: instance?:  string
#GetNetworkStateResponse: state?:    #NetworkState
#SetNetworkEnabledRequest: enabled?: bool
#SetNetworkEnabledResponse: status?: #NetworkRuntimeStatus
#NetworkRuntimeStatus: {
	supported?:       bool
	desired_enabled?: bool
	enabled?:         bool
	state?:           string
	message?:         string
	network_state?:   #NetworkState
}
#NetworkState: {
	module?:         string
	up?:             bool
	interface_name?: string
	interfaces?: [...#NetworkInterface]
	addresses?: [...#NetworkAddress]
	routes?: [...#NetworkRoute]
	wireguard_peers?: [...#WireGuardPeer]
	firewall_tables?: [...#FirewallTable]
	dns?: [...#DNSState]
	messages?: [...string]
}
#NetworkInterface: {
	name?:        string
	type?:        string
	index?:       int
	mtu?:         int
	up?:          bool
	master?:      string
	mac_address?: string
	kind?:        string
}
#NetworkAddress: {
	interface_name?: string
	cidr?:           string
	scope?:          string
}
#NetworkRoute: {
	interface_name?: string
	destination?:    string
	gateway?:        string
	source?:         string
	family?:         string
	table?:          string
	protocol?:       string
	scope?:          string
	priority?:       string
	kind?:           string
}
#WireGuardPeer: {
	public_key?: string
	endpoint?:   string
	allowed_ips?: [...string]
	latest_handshake?: string
	rx_bytes?:         uint
	tx_bytes?:         uint
}
#FirewallTable: {
	family?: string
	name?:   string
	chains?: [...#FirewallChain]
}
#FirewallChain: {
	name?:     string
	type?:     string
	hook?:     string
	priority?: string
	rules?: [...#FirewallRule]
}
#FirewallRule: {
	expressions?: [...string]
	packets?: uint
	bytes?:   uint
}
#DNSState: {
	scope?:  string
	domain?: string
	servers?: [...string]
	port?:   int
	active?: bool
	source?: string
}

#ExitRoute: {
	id?:            string
	device_id?:     string
	instance_id?:   string
	instance_name?: string
	public_ip?:     string
	location?:      string
	status?:        string
	dns_server?:    string
	cidrs?: [...string]
}
#GetExitRoutesRequest: instance?: string
#GetExitRoutesResponse: routes?: [...#ExitRoute]
#GetMobileTunnelConfigRequest: {
	instance?:   string
	device_id?:  string
	dns_server?: string
	cidrs?: [...string]
}
#MobileTunnelConfig: {
	config_id?:         string
	generated_at_unix?: int64
	instance_id?:       string
	instance_name?:     string
	peer_public_key?:   string
	peer_endpoint?:     string
	interface_addresses?: [...string]
	dns_servers?: [...string]
	included_routes?: [...string]
	excluded_routes?: [...string]
	mtu?: int
	allowed_ips?: [...string]
	persistent_keepalive_seconds?: int
	keychain_access_group?:        string
	keychain_account?:             string
	wireguard_private_key?:        string
}
#GetMobileTunnelConfigResponse: config?: #MobileTunnelConfig
#GetRuntimeStateRequest: {
	instance?:    string
	allow_stale?: bool
}
#GetRuntimeStateResponse: state?: #RuntimeState
#WatchChangesRequest: {
	include_snapshot?:      bool
	heartbeat_interval_ms?: uint32
}
#WatchChangesResponse: {
	sequence?: uint64
	table_names?: [...string]
	runtime_changed?: bool
	reason?:          string
}
#Task: {
	id?:            string
	stream?:        string
	subject_type?:  string
	subject_id?:    string
	owner_peer_id?: string
	status?:        string
	title?:         string
	message?:       string
	progress?:      int
	payload_json?:  string
	result_json?:   string
	error_message?: string
	attempts?:      int
	max_attempts?:  int
	created_at?:    string
	updated_at?:    string
	started_at?:    string
	finished_at?:   string
	confirmation?:  #WriteConfirmation
}
#TaskEvent: {
	id?:           string
	task_id?:      string
	status?:       string
	message?:      string
	progress?:     int
	details_json?: string
	created_at?:   string
}
#GetTasksRequest: {
	status?:       string
	stream?:       string
	subject_type?: string
	subject_id?:   string
	max_results?:  int
	instance?:     string
}
#GetTasksResponse: {
	tasks?: [...#Task]
	truncated?: bool
}
#GetTaskRequest: {
	id?:             string
	include_events?: bool
	instance?:       string
}
#GetTaskResponse: {
	task?: #Task
	events?: [...#TaskEvent]
}
#TaskProgressUpdate: {
	task_id?:      string
	status?:       string
	message?:      string
	progress?:     int
	details_json?: string
	created_at?:   string
	// True when the task state was saved and its local root published; this is
	// not Swarmion event applied_durably or content durability.
	durable?:      bool
	confirmation?: #WriteConfirmation
}
#WatchTaskRequest: {
	id?:                    string
	include_snapshot?:      bool
	include_events?:        bool
	heartbeat_interval_ms?: uint
}
#WatchTaskResponse: {
	sequence?: uint
	task?:     #Task
	events?: [...#TaskEvent]
	update?:    #TaskProgressUpdate
	heartbeat?: bool
}
#SetExitRouteRequest: {
	instance?:   string
	device_id?:  string
	dns_server?: string
	cidrs?: [...string]
}
#SetExitRouteResponse: {
	route?:        #ExitRoute
	confirmation?: #WriteConfirmation
}
#ClearExitRouteRequest: {
	device_id?: string
}
#ClearExitRouteResponse: confirmation?: #WriteConfirmation

#RuntimeState: {
	peer_id?:                       string
	manifest_digest?:               string
	checkpoint_root_hash?:          string
	tentative_root_hash?:           string
	protocol_checkpoint_root_hash?: string
	durable_main_root_hash?:        string
	state_providers?: [...string]
	fatal_state?:                    string
	runtime_refresh_pending?:        bool
	runtime_refresh_last_error?:     string
	runtime_checkpoint_pending?:     bool
	runtime_checkpoint_last_error?:  string
	runtime_materialization_policy?: string
	peer_statuses?: [...#RuntimePeerStatus]
	compatibility?: [...#RuntimeCompatibility]
	content_sync_trace?: [...string]
	protocol_checkpoint_digest?: string
	read_consistency?:           string
	read_error?:                 string
	// Exact-event content_dissent observations recorded by this backend process.
	event_receipt_content_dissent_observations?: uint
	// Swarmion peers for which the application-owned transport has a route.
	routed_peers?: [...string]
	// Routed peers participating in this Swarmion database scope.
	participating_peers?: [...string]
	// The bounded Swarmion messaging overlay. This is not physical connectivity.
	logical_peers?: [...string]
	logical_peer_target?: int
	// Peers with a live connection on the application-owned physical host.
	physical_connected_peers?: [...string]
	os_version?:          string
	os_active_slot?:      string
	os_boot_committed?:   bool
	os_verity_root_hash?: string
}
#RuntimePeerStatus: {
	peer_id?:        string
	state_provider?: bool
	compatible?:     bool
	incompatible?:   bool
	ignored?:        bool
	relay_only?:     bool
	addresses?: [...string]
	last_dial_errors?: [string]: string
	reason?:                   string
	replication_priority?:     int
	replication_device_class?: string
	routed?:                   bool
	participating?:            bool
	logical?:                  bool
	physical_connected?:       bool
	last_routed_at_unix_nano?: int
}
#RuntimeCompatibility: {
	peer_id?:       string
	local_digest?:  string
	remote_digest?: string
	compatible?:    bool
	blocking?:      bool
	reason?:        string
}

#CloudImage: {
	provider?:     string
	url?:          string
	digest?:       string
	release_date?: int
}
#ProvisionerImage: {
	id?:              string
	name?:            string
	logical_name?:    string
	date_suffix?:     string
	location?:        string
	updated_at_unix?: int64
	canonical?:       bool
}
#Release: {
	cloud_images?: [string]: #CloudImage
	version?:      string
	description?:  string
	release_date?: int
}
#GetProtosdReleasesRequest: {}
#GetProtosdReleasesResponse: releases?: [...#Release]
#GetProvisionerImagesRequest: name?: string
#GetProvisionerImagesResponse: images?: [string]: #ProvisionerImage
#UploadProvisionerImageRequest: {
	image_path?:       string
	image_name?:       string
	provisioner_name?: string
	location?:         string
	timeout?:          int
}
#UploadProvisionerImageResponse: {
	id?:      string
	task_id?: string
}
#RemoveProvisionerImageRequest: {
	image_name?:       string
	provisioner_name?: string
	location?:         string
}
#RemoveProvisionerImageResponse: {}
#ImageContentDescriptor: {
	media_type?: string
	digest?:     string
	size_bytes?: uint
	platform?:   string
	annotations?: [string]: string
}
#GetInstanceImageRequest: {
	instance?:        string
	image_ref?:       string
	include_content?: bool
}
#GetInstanceImageResponse: {
	found?:         bool
	image_ref?:     string
	target_digest?: string
	platform?:      string
	labels?: [string]: string
	has_content?: bool
	target?:      #ImageContentDescriptor
	descriptors?: [...#ImageContentDescriptor]
}
#UploadInstanceImageArchiveRequest: {
	instance?:     string
	archive_path?: string
	image_ref?:    string
}
#UploadInstanceImageArchiveResponse: {
	task_id?: string
}

#Commit: {
	hash?:      string
	committer?: string
	message?:   string
	states?: [...string]
	date_unix?: int
	parent_hashes?: [...string]
	refs?: [...string]
	root_hash?:        string
	epoch_seq?:        uint64
	epoch_id?:         string
	write_id?:         string
	author_id?:        string
	replicated_peers?: int32
}
#CommitGraphRelation: {
	parent_hash?: string
	parent_row?:  int
	from_lane?:   int
	to_lane?:     int
	visible?:     bool
}
#CommitGraphItem: {
	commit?: #Commit
	row?:    int
	lane?:   int
	active_lanes?: [...int]
	relations?: [...#CommitGraphRelation]
}
#CommitGraph: {
	items?: [...#CommitGraphItem]
	lane_count?: int
}
#GetLocalCommitsRequest: {}
#GetLocalCommitsResponse: {
	commits?: [...#Commit]
	graph?: #CommitGraph
}
#GetRemoteCommitsRequest: remote?: string
#GetRemoteCommitsResponse: {
	commits?: [...#Commit]
	graph?: #CommitGraph
}
#CommitDiffValue: {
	value?:   string
	is_null?: bool
}
#CommitDiffField: {
	name?:        string
	before?:      #CommitDiffValue
	after?:       #CommitDiffValue
	before_cue?:  string
	after_cue?:   string
	changed?:     bool
}
#CommitDiffRow: {
	change_type?: string
	key?:         string
	fields?:      [...#CommitDiffField]
	before_cue?:  string
	after_cue?:   string
	cue?:         string
}
#CommitDiffTable: {
	name?: string
	rows?: [...#CommitDiffRow]
	cue?:  string
}
#CommitDiffTaskContext: {
	id?:             string
	stream?:         string
	subject_type?:   string
	subject_id?:     string
	owner_peer_id?:  string
	status?:         string
	title?:          string
	message?:        string
	progress?:       int
	change_sources?: [...string]
	event_count?:    int
	summary?:        string
}
#CommitDiff: {
	base_hash?:     string
	target_hash?:   string
	tables?:        [...#CommitDiffTable]
	cue?:           string
	truncated?:     bool
	message?:       string
	unified_diff?: string
	related_tasks?: [...#CommitDiffTaskContext]
	sql?: string
}
#GetCommitDiffRequest: {
	commit_hash?: string
	base_hash?:   string
	remote?:      string
}
#GetCommitDiffResponse: diff?: #CommitDiff
#SqlCell: {
	value?:   string
	is_null?: bool
}
#SqlRow: cells?: [...#SqlCell]
#ExecuteSqlRequest: {
	sql?:          string
	max_rows?:     int
	as_of_commit?: string
}
#ExecuteSqlResponse: {
	columns?: [...string]
	rows?: [...#SqlRow]
	rows_affected?: int
	truncated?:     bool
	message?:       string
	as_of_commit?:  string
}

#CoreEndpoint: {
	kind?:    string
	address?: string
	active?:  bool
	message?: string
}
#HostAgentConnectionStatus: {
	connected?: bool
	socket?:    string
	message?:   string
}
#SystemStatus: {
	core_status?:  string
	work_dir?:     string
	capabilities?: string
	p2p_port?:     int
	endpoints?: [...#CoreEndpoint]
	host_agent?:           #HostAgentConnectionStatus
	network_enabled?:      bool
	host_agent_supported?: bool
	network?:              #NetworkRuntimeStatus
}
#GetSystemStatusRequest: {}
#GetSystemStatusResponse: status?: #SystemStatus

// The overview is the home summary: every machine with its health and apps,
// every app with how this device reaches it, and the mesh around them.
#OverviewMachine: {
	name?:          string
	provider?:      string
	cloud_type?:    string
	location?:      string
	state?:         string
	admin_api?:     string
	sync_routed?:   bool
	public_ip?:     string
	exit_capable?:  bool
	is_exit_route?: bool
	local?:         bool
	apps?: [...string]
}
#Overview: {
	organisation_name?: string
	machines?: [...#OverviewMachine]
	apps?: [...#App]
	devices_total?:      int
	tasks_running?:      int
	exit_route_machine?: string
	network_up?:         bool
	network_message?:    string
	peers_routed?:       int
	peers_total?:        int
	head_commit?:         string
	people_total?:        int
	devices_online?:      int
	epoch_seq?:           uint64
	resilience_score?:    int32
	resilience_headline?: string
	swarmfs_bytes?:       int64
	pending_approvals?:   int32
}

//
// Meta OS domain types: Spaces, SwarmFS Files, Continuity, Catalog, Personas & Chat
//

#CreateEpochCheckpointRequest: {}
#CreateEpochCheckpointResponse: {
	epoch_seq?:      uint64
	epoch_id?:       string
	genesis_commit?: string
	genesis_root?:   string
}

#Space: {
	id?:                string
	name?:              string
	kind?:              string
	color?:             string
	swarmfs_scope?:     string
	swarmfs_namespace?: string
	description?:       string
	created_at?:        string
}
#ListSpacesRequest: {}
#ListSpacesResponse: spaces?: [...#Space]
#CreateSpaceRequest: {
	name?:        string
	kind?:        string
	color?:       string
	description?: string
}
#CreateSpaceResponse: space?: #Space

#SpaceFileEntry: {
	space_id?:       string
	name?:           string
	path?:           string
	is_dir?:         bool
	size_bytes?:     uint64
	mod_time_unix?:  int64
	logical_hash?:   string
	pinned_offline?: bool
	sync_state?:     string
}
#ListSpaceFilesRequest: {
	space_id?: string
	path?:     string
}
#ListSpaceFilesResponse: {
	space_id?: string
	path?:     string
	entries?: [...#SpaceFileEntry]
}
#ReadSpaceFileRequest: {
	space_id?: string
	path?:     string
}
#ReadSpaceFileResponse: {
	space_id?:     string
	path?:         string
	content?:      bytes
	size_bytes?:   uint64
	logical_hash?: string
	commit_hash?:  string
}
#WriteSpaceFileRequest: {
	space_id?: string
	path?:     string
	content?:  bytes
	message?:  string
}
#WriteSpaceFileResponse: {
	space_id?:     string
	path?:         string
	size_bytes?:   uint64
	logical_hash?: string
	commit_hash?:  string
}
#CreateSpaceFolderRequest: {
	space_id?: string
	path?:     string
}
#CreateSpaceFolderResponse: {}
#DeleteSpaceFileRequest: {
	space_id?: string
	path?:     string
}
#DeleteSpaceFileResponse: {}
#SetFilePinPolicyRequest: {
	space_id?: string
	path?:     string
	pinned?:   bool
}
#SetFilePinPolicyResponse: {}
#CreateFileShareLinkRequest: {
	space_id?: string
	path?:     string
}
#CreateFileShareLinkResponse: {
	capability_uri?: string
}
#StorageSummary: {
	space_id?:         string
	scope?:            string
	namespace?:        string
	head_commit?:      string
	tree_root?:        string
	blob_store_bytes?: int64
	mounted_spaces?:   int32
	pinned_paths?:     int32
	reads?:            uint64
	writes?:           uint64
	cipher?:           string
	healthy?:          bool
}
#GetStorageSummaryRequest: {
	space_id?: string
}
#GetStorageSummaryResponse: summary?: #StorageSummary

#ContinuityCopy: {
	name?:       string
	kind?:       string
	location?:   string
	status?:     string
	detail?:     string
	last_check?: string
}
#ContinuitySnapshot: {
	id?:          string
	space_id?:    string
	target_kind?: string
	label?:       string
	commit_hash?: string
	root_hash?:   string
	swarmfs_ref?: string
	size_bytes?:  int64
	verified_at?: string
	status?:      string
	created_at?:  string
}
#ContinuityStatus: {
	space_id?:             string
	space_name?:           string
	resilience_score?:     int32
	headline?:             string
	summary?:              string
	epoch_seq?:            uint64
	epoch_id?:             string
	archived_epochs?:      int32
	head_commit?:          string
	swarmfs_bytes?:        int64
	swarmfs_healthy?:      bool
	swarmfs_cipher?:       string
	vault_sealed_secrets?: int32
	cedar_members?:        int32
	cedar_policies?:       int32
	responsive_peers?:     int32
	copies?: [...#ContinuityCopy]
	snapshots?: [...#ContinuitySnapshot]
}
#GetContinuityStatusRequest: {
	space_id?: string
}
#GetContinuityStatusResponse: status?: #ContinuityStatus
#CreateContinuitySnapshotRequest: {
	space_id?: string
	label?:    string
}
#CreateContinuitySnapshotResponse: snapshot?: #ContinuitySnapshot

#AppCatalogItem: {
	id?:            string
	name?:          string
	category?:      string
	mode?:          string
	summary?:       string
	installer_ref?: string
	web_port?:      int32
	persistence?:   bool
	permissions?: [...string]
	manifest_cue?: string
}
#ListAppCatalogRequest: {}
#ListAppCatalogResponse: items?: [...#AppCatalogItem]
#AppGrant: {
	id?:           string
	app_id?:       string
	space_id?:     string
	subject_kind?: string
	subject_id?:   string
	capability?:   string
	granted_by?:   string
	created_at?:   string
}
#ListAppGrantsRequest: app_id?: string
#ListAppGrantsResponse: grants?: [...#AppGrant]
#SetAppGrantRequest: {
	app_id?:       string
	space_id?:     string
	subject_kind?: string
	subject_id?:   string
	capability?:   string
}
#SetAppGrantResponse: grant?: #AppGrant
#RevokeAppGrantRequest: grant_id?: string
#RevokeAppGrantResponse: {}

#Persona: {
	id?:              string
	space_id?:        string
	name?:            string
	role?:            string
	description?:     string
	host_machine_id?: string
	autonomy_tier?:   string
	public_key?:      string
	status?:          string
	created_at?:      string
}
#ListPersonasRequest: space_id?: string
#ListPersonasResponse: personas?: [...#Persona]
#CreatePersonaRequest: {
	space_id?:        string
	name?:            string
	role?:            string
	description?:     string
	autonomy_tier?:   string
	host_machine_id?: string
}
#CreatePersonaResponse: persona?: #Persona
#UpdatePersonaAutonomyRequest: {
	persona_id?:    string
	autonomy_tier?: string
}
#UpdatePersonaAutonomyResponse: persona?: #Persona

#ChatThread: {
	id?:         string
	space_id?:   string
	title?:      string
	kind?:       string
	persona_id?: string
	pinned?:     bool
	updated_at?: string
	created_at?: string
}
#ChatTraceEntry: {
	tool?:   string
	detail?: string
	status?: string
}
#ChatMessage: {
	id?:               string
	thread_id?:        string
	space_id?:         string
	author_kind?:      string
	author_id?:        string
	author_name?:      string
	author_device?:    string
	summary?:          string
	plan_steps?: [...string]
	trace?: [...#ChatTraceEntry]
	approval_status?:  string
	approval_title?:   string
	write_event_id?:   string
	replicated_peers?: int32
	created_at?:       string
}
#ListChatThreadsRequest: space_id?: string
#ListChatThreadsResponse: threads?: [...#ChatThread]
#CreateChatThreadRequest: {
	space_id?:   string
	title?:      string
	kind?:       string
	persona_id?: string
}
#CreateChatThreadResponse: thread?: #ChatThread
#ListChatMessagesRequest: thread_id?: string
#ListChatMessagesResponse: messages?: [...#ChatMessage]
#SendChatMessageRequest: {
	thread_id?: string
	text?:      string
}
#SendChatMessageResponse: {
	user_message?:  #ChatMessage
	reply_message?: #ChatMessage
}
#ResolveChatApprovalRequest: {
	message_id?: string
	approve?:    bool
}
#ResolveChatApprovalResponse: {
	outcome_message?: #ChatMessage
}
#SetInstanceOSVersionRequest: {
	instance?:           string
	desired_os_version?: string
	os_release_url?:     string
}
#SetInstanceOSVersionResponse: {
	updated_instance_ids?: [...string]
	confirmation?: #WriteConfirmation
}
#PublishOSReleaseRequest: {
	meta_path?:     string
	priv_key_path?: string
	copy_chunks?:   bool
}
#PublishOSReleaseResponse: {
	version?:           string
	arch?:              string
	signer_public_key?: string
	verity_root_hash?:  string
	slot_total_bytes?:  uint64
	uki_total_bytes?:   uint64
}
// ErrorDetail rides on every failed call as a gRPC status detail: a stable
// code, a short title and a hint people can act on. The status message keeps
// the full diagnostic text.
#ErrorDetail: {
	code?:  string
	title?: string
	hint?:  string
}
#GetOverviewRequest: {}
#GetOverviewResponse: overview?: #Overview
#StartHostAgentRequest: {}
#StartHostAgentResponse: status?: #HostAgentConnectionStatus
#StopHostAgentRequest: {}
#StopHostAgentResponse: status?: #HostAgentConnectionStatus

contract: {
	surface: "client-api-grpc"
	migration: {
		id:                  "protos-client-api-v0.1"
		lineage_id:          "protos.client_api"
		from_version:        "0.0"
		to_version:          "0.1"
		compatibility:       "breaking"
		backward_compatible: false
		forward_compatible:  false
	}
	proto: {
		syntax:     "proto3"
		package:    "apic"
		go_package: "github.com/protosio/protos/internal/apic;proto"
		services: [{
			name: "ProtosClientApi"
			rpcs: [
				{name: "Init", request: "InitRequest", response: "InitResponse"},
				{name: "GetUserDevices", request: "GetUserDevicesRequest", response: "GetUserDevicesResponse"},
				{name: "ListPeople", request: "ListPeopleRequest", response: "ListPeopleResponse"},
				{name: "GetUserInfo", request: "GetUserInfoRequest", response: "GetUserInfoResponse"},
				{name: "ListOrganisations", request: "ListOrganisationsRequest", response: "ListOrganisationsResponse"},
				{name: "StartDeviceInvite", request: "StartDeviceInviteRequest", response: "StartDeviceInviteResponse"},
				{name: "StopDeviceInvite", request: "StopDeviceInviteRequest", response: "StopDeviceInviteResponse"},
				{name: "ListNearbyOrganisations", request: "ListNearbyOrganisationsRequest", response: "ListNearbyOrganisationsResponse"},
				{name: "JoinOrganisation", request: "JoinOrganisationRequest", response: "JoinOrganisationResponse"},
				{name: "GetLocalSSHKey", request: "GetLocalSSHKeyRequest", response: "GetLocalSSHKeyResponse"},
				{name: "GetApps", request: "GetAppsRequest", response: "GetAppsResponse"},
				{name: "CreateApp", request: "CreateAppRequest", response: "CreateAppResponse"},
				{name: "StartApp", request: "StartAppRequest", response: "StartAppResponse"},
				{name: "StopApp", request: "StopAppRequest", response: "StopAppResponse"},
				{name: "RemoveApp", request: "RemoveAppRequest", response: "RemoveAppResponse"},
				{name: "GetAppLogs", request: "GetAppLogsRequest", response: "GetAppLogsResponse"},
				{name: "GetSupportedProvisioners", request: "GetSupportedProvisionersRequest", response: "GetSupportedProvisionersResponse"},
				{name: "GetProvisioners", request: "GetProvisionersRequest", response: "GetProvisionersResponse"},
				{name: "GetProvisioner", request: "GetProvisionerRequest", response: "GetProvisionerResponse"},
				{name: "AddProvisioner", request: "AddProvisionerRequest", response: "AddProvisionerResponse"},
				{name: "RemoveProvisioner", request: "RemoveProvisionerRequest", response: "RemoveProvisionerResponse"},
				{name: "GetInstances", request: "GetInstancesRequest", response: "GetInstancesResponse"},
				{name: "GetInstance", request: "GetInstanceRequest", response: "GetInstanceResponse"},
				{name: "GetInstanceDeployOptions", request: "GetInstanceDeployOptionsRequest", response: "GetInstanceDeployOptionsResponse"},
				{name: "DeployInstance", request: "DeployInstanceRequest", response: "DeployInstanceResponse"},
				{name: "RemoveInstance", request: "RemoveInstanceRequest", response: "RemoveInstanceResponse"},
				{name: "StartInstance", request: "StartInstanceRequest", response: "StartInstanceResponse"},
				{name: "StopInstance", request: "StopInstanceRequest", response: "StopInstanceResponse"},
				{name: "GetInstanceKey", request: "GetInstanceKeyRequest", response: "GetInstanceKeyResponse"},
				{name: "GetInstanceLogs", request: "GetInstanceLogsRequest", response: "GetInstanceLogsResponse"},
				{name: "InitInstance", request: "InitInstanceRequest", response: "InitInstanceResponse"},
				{name: "UpdateInstance", request: "UpdateInstanceRequest", response: "UpdateInstanceResponse"},
				{name: "GetNetworkState", request: "GetNetworkStateRequest", response: "GetNetworkStateResponse"},
				{name: "SetNetworkEnabled", request: "SetNetworkEnabledRequest", response: "SetNetworkEnabledResponse"},
				{name: "GetExitRoutes", request: "GetExitRoutesRequest", response: "GetExitRoutesResponse"},
				{name: "GetMobileTunnelConfig", request: "GetMobileTunnelConfigRequest", response: "GetMobileTunnelConfigResponse"},
				{name: "GetRuntimeState", request: "GetRuntimeStateRequest", response: "GetRuntimeStateResponse"},
				{name: "WatchChanges", request: "WatchChangesRequest", response: "WatchChangesResponse", response_stream: true},
				{name: "GetTasks", request: "GetTasksRequest", response: "GetTasksResponse"},
				{name: "GetTask", request: "GetTaskRequest", response: "GetTaskResponse"},
				{name: "WatchTask", request: "WatchTaskRequest", response: "WatchTaskResponse", response_stream: true},
				{name: "SetExitRoute", request: "SetExitRouteRequest", response: "SetExitRouteResponse"},
				{name: "ClearExitRoute", request: "ClearExitRouteRequest", response: "ClearExitRouteResponse"},
				{name: "GetProtosdReleases", request: "GetProtosdReleasesRequest", response: "GetProtosdReleasesResponse"},
				{name: "GetProvisionerImages", request: "GetProvisionerImagesRequest", response: "GetProvisionerImagesResponse"},
				{name: "UploadProvisionerImage", request: "UploadProvisionerImageRequest", response: "UploadProvisionerImageResponse"},
				{name: "RemoveProvisionerImage", request: "RemoveProvisionerImageRequest", response: "RemoveProvisionerImageResponse"},
				{name: "GetInstanceImage", request: "GetInstanceImageRequest", response: "GetInstanceImageResponse"},
				{name: "UploadInstanceImageArchive", request: "UploadInstanceImageArchiveRequest", response: "UploadInstanceImageArchiveResponse"},
				{name: "GetSystemStatus", request: "GetSystemStatusRequest", response: "GetSystemStatusResponse"},
				{name: "GetOverview", request: "GetOverviewRequest", response: "GetOverviewResponse"},
				{name: "StartHostAgent", request: "StartHostAgentRequest", response: "StartHostAgentResponse"},
				{name: "StopHostAgent", request: "StopHostAgentRequest", response: "StopHostAgentResponse"},
				{name: "GetLocalCommits", request: "GetLocalCommitsRequest", response: "GetLocalCommitsResponse"},
				{name: "GetRemoteCommits", request: "GetRemoteCommitsRequest", response: "GetRemoteCommitsResponse"},
				{name: "GetCommitDiff", request: "GetCommitDiffRequest", response: "GetCommitDiffResponse"},
				{name: "ExecuteSql", request: "ExecuteSqlRequest", response: "ExecuteSqlResponse"},
				{name: "CreateEpochCheckpoint", request: "CreateEpochCheckpointRequest", response: "CreateEpochCheckpointResponse"},
				{name: "ListSpaces", request: "ListSpacesRequest", response: "ListSpacesResponse"},
				{name: "CreateSpace", request: "CreateSpaceRequest", response: "CreateSpaceResponse"},
				{name: "ListSpaceFiles", request: "ListSpaceFilesRequest", response: "ListSpaceFilesResponse"},
				{name: "ReadSpaceFile", request: "ReadSpaceFileRequest", response: "ReadSpaceFileResponse"},
				{name: "WriteSpaceFile", request: "WriteSpaceFileRequest", response: "WriteSpaceFileResponse"},
				{name: "CreateSpaceFolder", request: "CreateSpaceFolderRequest", response: "CreateSpaceFolderResponse"},
				{name: "DeleteSpaceFile", request: "DeleteSpaceFileRequest", response: "DeleteSpaceFileResponse"},
				{name: "SetFilePinPolicy", request: "SetFilePinPolicyRequest", response: "SetFilePinPolicyResponse"},
				{name: "CreateFileShareLink", request: "CreateFileShareLinkRequest", response: "CreateFileShareLinkResponse"},
				{name: "GetStorageSummary", request: "GetStorageSummaryRequest", response: "GetStorageSummaryResponse"},
				{name: "GetContinuityStatus", request: "GetContinuityStatusRequest", response: "GetContinuityStatusResponse"},
				{name: "CreateContinuitySnapshot", request: "CreateContinuitySnapshotRequest", response: "CreateContinuitySnapshotResponse"},
				{name: "ListAppCatalog", request: "ListAppCatalogRequest", response: "ListAppCatalogResponse"},
				{name: "ListAppGrants", request: "ListAppGrantsRequest", response: "ListAppGrantsResponse"},
				{name: "SetAppGrant", request: "SetAppGrantRequest", response: "SetAppGrantResponse"},
				{name: "RevokeAppGrant", request: "RevokeAppGrantRequest", response: "RevokeAppGrantResponse"},
				{name: "ListPersonas", request: "ListPersonasRequest", response: "ListPersonasResponse"},
				{name: "CreatePersona", request: "CreatePersonaRequest", response: "CreatePersonaResponse"},
				{name: "UpdatePersonaAutonomy", request: "UpdatePersonaAutonomyRequest", response: "UpdatePersonaAutonomyResponse"},
				{name: "ListChatThreads", request: "ListChatThreadsRequest", response: "ListChatThreadsResponse"},
				{name: "CreateChatThread", request: "CreateChatThreadRequest", response: "CreateChatThreadResponse"},
				{name: "ListChatMessages", request: "ListChatMessagesRequest", response: "ListChatMessagesResponse"},
				{name: "SendChatMessage", request: "SendChatMessageRequest", response: "SendChatMessageResponse"},
				{name: "ResolveChatApproval", request: "ResolveChatApprovalRequest", response: "ResolveChatApprovalResponse"},
				{name: "SetInstanceOSVersion", request: "SetInstanceOSVersionRequest", response: "SetInstanceOSVersionResponse"},
				{name: "PublishOSRelease", request: "PublishOSReleaseRequest", response: "PublishOSReleaseResponse"},
			]
		}]
		declarations: [
			{kind: "message", name: "InitRequest", fields: [
				{type: "string", name: "username", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "organisation", number: 3},
			]},
			{kind: "message", name: "InitResponse", fields: []},
			{kind: "message", name: "UserDevice", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "public_key", number: 3},
				{type: "string", name: "public_key_wireguard", number: 4},
			]},
			{kind: "message", name: "GetUserDevicesRequest", fields: []},
			{kind: "message", name: "GetUserDevicesResponse", fields: [
				{rule: "repeated", type: "UserDevice", name: "devices", number: 1},
			]},
			{kind: "message", name: "GetUserInfoRequest", fields: []},
			{kind: "message", name: "GetUserInfoResponse", fields: [
				{type: "string", name: "username", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "bool", name: "is_admin", number: 3},
				{type: "string", name: "organisation_id", number: 4},
				{type: "string", name: "organisation_name", number: 5},
			]},
			{kind: "message", name: "Organisation", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "created_at", number: 3},
			]},
			{kind: "message", name: "ListOrganisationsRequest", fields: []},
			{kind: "message", name: "ListOrganisationsResponse", fields: [
				{rule: "repeated", type: "Organisation", name: "organisations", number: 1},
			]},
			{kind: "message", name: "StartDeviceInviteRequest", fields: [
				{type: "string", name: "organisation_id", number: 1},
				{type: "string", name: "channel", number: 2},
				{type: "string", name: "join_mode", number: 3},
				{type: "string", name: "username", number: 4},
			]},
			{kind: "message", name: "StartDeviceInviteResponse", fields: [
				{type: "string", name: "invite_id", number: 1},
				{type: "int64", name: "expires_at_unix", number: 2},
				{type: "string", name: "advertise_name", number: 3},
				{type: "string", name: "advertise_service", number: 4},
				{type: "string", name: "channel", number: 5},
				{type: "string", name: "verification_code", number: 6},
				{type: "string", name: "join_mode", number: 7},
			]},
			{kind: "message", name: "StopDeviceInviteRequest", fields: [
				{type: "string", name: "invite_id", number: 1},
				{type: "string", name: "channel", number: 2},
			]},
			{kind: "message", name: "StopDeviceInviteResponse", fields: [
				{type: "bool", name: "stopped", number: 1},
			]},
			{kind: "message", name: "NearbyOrganisation", fields: [
				{type: "string", name: "organisation_id", number: 1},
				{type: "string", name: "organisation_name", number: 2},
				{type: "string", name: "device_name", number: 3},
				{type: "string", name: "peer_id", number: 4},
				{type: "string", name: "invite_id", number: 5},
				{type: "string", name: "channel", number: 6},
				{type: "string", name: "join_mode", number: 7},
			]},
			{kind: "message", name: "ListNearbyOrganisationsRequest", fields: [
				{type: "string", name: "channel", number: 1},
				{type: "string", name: "join_mode", number: 2},
			]},
			{kind: "message", name: "PersonDevice", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "peer_id", number: 3},
				{type: "bool", name: "online", number: 4},
				{type: "bool", name: "this_device", number: 5},
			]},
			{kind: "message", name: "Person", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "username", number: 2},
				{type: "string", name: "name", number: 3},
				{type: "bool", name: "you", number: 4},
				{type: "bool", name: "disabled", number: 5},
				{rule: "repeated", type: "PersonDevice", name: "devices", number: 6},
				{type: "int32", name: "devices_online", number: 7},
			]},
			{kind: "message", name: "ListPeopleRequest", fields: []},
			{kind: "message", name: "ListPeopleResponse", fields: [
				{rule: "repeated", type: "Person", name: "people", number: 1},
			]},
			{kind: "message", name: "ListNearbyOrganisationsResponse", fields: [
				{rule: "repeated", type: "NearbyOrganisation", name: "organisations", number: 1},
			]},
			{kind: "message", name: "JoinOrganisationRequest", fields: [
				{type: "string", name: "organisation_id", number: 1},
				{type: "string", name: "peer_id", number: 2},
				{type: "string", name: "invite_id", number: 3},
				{type: "string", name: "username", number: 4},
				{type: "string", name: "name", number: 5},
				{type: "string", name: "channel", number: 6},
				{type: "string", name: "verification_code", number: 7},
				{type: "string", name: "join_mode", number: 8},
			]},
			{kind: "message", name: "JoinOrganisationResponse", fields: []},
			{kind: "message", name: "GetLocalSSHKeyRequest", fields: []},
			{kind: "message", name: "GetLocalSSHKeyResponse", fields: [
				{type: "string", name: "public", number: 1},
				{type: "string", name: "private", number: 2},
			]},
			{kind: "message", name: "App", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "version", number: 3},
				{type: "string", name: "status", number: 4},
				{type: "string", name: "instance_name", number: 5},
				{type: "string", name: "ip", number: 6},
				{type: "string", name: "installer", number: 7},
				{type: "bool", name: "persistence", number: 8},
				{type: "string", name: "runtime_status", number: 9},
				{type: "string", name: "desired_status", number: 10},
				{type: "string", name: "url", number: 11},
				{type: "bool", name: "reachable", number: 12},
				{type: "string", name: "reachability", number: 13},
				{type: "int32", name: "web_port", number: 14},
				{type: "string", name: "phase", number: 15},
				{type: "string", name: "space_id", number: 16},
				{type: "string", name: "app_mode", number: 17},
				{type: "string", name: "catalog_id", number: 18},
				{type: "string", name: "manifest_cue", number: 19},
			]},
			{kind: "message", name: "GetAppsRequest", fields: []},
			{kind: "message", name: "GetAppsResponse", fields: [
				{rule: "repeated", type: "App", name: "apps", number: 1},
			]},
			{kind: "message", name: "CreateAppRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "installer_id", number: 2},
				{type: "string", name: "instance_id", number: 3},
				{type: "bool", name: "persistence", number: 4},
				{type: "int32", name: "web_port", number: 5},
				{type: "string", name: "space_id", number: 6},
				{type: "string", name: "app_mode", number: 7},
				{type: "string", name: "catalog_id", number: 8},
				{type: "string", name: "manifest_cue", number: 9},
			]},
			{kind: "message", name: "CreateAppResponse", fields: [
				{type: "string", name: "id", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
			]},
			{kind: "message", name: "StartAppRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "StartAppResponse", fields: [{type: "WriteConfirmation", name: "confirmation", number: 1}]},
			{kind: "message", name: "StopAppRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "StopAppResponse", fields: [{type: "WriteConfirmation", name: "confirmation", number: 1}]},
			{kind: "message", name: "RemoveAppRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "RemoveAppResponse", fields: [{type: "WriteConfirmation", name: "confirmation", number: 1}]},
			{kind: "message", name: "GetAppLogsRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetAppLogsResponse", fields: [{type: "bytes", name: "logs", number: 1}]},
			{kind: "message", name: "ProvisionerMachineSpec", fields: [
				{type: "int32", name: "cores", number: 1},
				{type: "int32", name: "memory", number: 2},
				{type: "int32", name: "default_storage", number: 3},
				{type: "int32", name: "bandwidth", number: 4},
				{type: "int32", name: "included_data_transfer", number: 5},
				{type: "bool", name: "baremetal", number: 6},
				{type: "float", name: "price_monthly", number: 7},
			]},
			{kind: "message", name: "ProvisionerType", fields: [
				{type: "string", name: "name", number: 1},
				{rule: "repeated", type: "string", name: "authentication_fields", number: 2},
			]},
			{kind: "message", name: "Provisioner", fields: [
				{type: "string", name: "name", number: 1},
				{type: "ProvisionerType", name: "type", number: 2},
				{rule: "repeated", type: "string", name: "supported_locations", number: 3},
				{type: "map<string, ProvisionerMachineSpec>", name: "supported_machines", number: 4},
			]},
			{kind: "message", name: "GetSupportedProvisionersRequest", fields: []},
			{kind: "message", name: "GetSupportedProvisionersResponse", fields: [{rule: "repeated", type: "ProvisionerType", name: "provisioner_types", number: 1}]},
			{kind: "message", name: "GetProvisionersRequest", fields: []},
			{kind: "message", name: "GetProvisionersResponse", fields: [{rule: "repeated", type: "Provisioner", name: "provisioners", number: 1}]},
			{kind: "message", name: "GetProvisionerRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetProvisionerResponse", fields: [{type: "Provisioner", name: "provisioner", number: 1}]},
			{kind: "message", name: "AddProvisionerRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "type", number: 2},
				{type: "map<string, string>", name: "credentials", number: 3},
			]},
			{kind: "message", name: "AddProvisionerResponse", fields: []},
			{kind: "message", name: "RemoveProvisionerRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "RemoveProvisionerResponse", fields: []},
			{kind: "message", name: "CloudInstance", reserved_names: ["replication_connected"], fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "public_ip", number: 2},
				{type: "string", name: "internal_ip", number: 3},
				{type: "string", name: "cloud_name", number: 4},
				{type: "string", name: "cloud_type", number: 5},
				{type: "string", name: "vm_id", number: 6},
				{type: "string", name: "location", number: 7},
				{type: "string", name: "public_key", number: 8},
				{type: "string", name: "public_key_wireguard", number: 9},
				{type: "string", name: "protos_version", number: 10},
				{type: "string", name: "status", number: 11},
				{type: "string", name: "architecture", number: 12},
				{type: "map<string, string>", name: "peers", number: 13},
				{type: "string", name: "provider_status", number: 14},
				{type: "string", name: "admin_api_reachability", number: 15},
				{type: "bool", name: "replication_routed", number: 16},
				{type: "string", name: "admin_last_error", number: 17},
				{type: "string", name: "admin_last_seen", number: 18},
				{type: "string", name: "peer_id", number: 19},
				{type: "string", name: "desired_os_version", number: 20},
				{type: "string", name: "os_release_url", number: 21},
			]},
			{kind: "message", name: "GetInstancesRequest", fields: []},
			{kind: "message", name: "GetInstancesResponse", fields: [{rule: "repeated", type: "CloudInstance", name: "instances", number: 1}]},
			{kind: "message", name: "GetInstanceRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetInstanceResponse", fields: [{type: "CloudInstance", name: "instance", number: 1}]},
			{kind: "message", name: "InstanceDeployFieldOption", fields: [
				{type: "string", name: "value", number: 1},
				{type: "string", name: "label", number: 2},
				{type: "string", name: "description", number: 3},
			]},
			{kind: "message", name: "InstanceDeployField", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "label", number: 2},
				{type: "string", name: "kind", number: 3},
				{type: "bool", name: "required", number: 4},
				{type: "bool", name: "visible", number: 5},
				{type: "string", name: "value", number: 6},
				{type: "string", name: "helper", number: 7},
				{rule: "repeated", type: "InstanceDeployFieldOption", name: "options", number: 8},
			]},
			{kind: "message", name: "GetInstanceDeployOptionsRequest", fields: [
				{type: "string", name: "provisioner", number: 1},
				{type: "string", name: "location", number: 2},
			]},
			{kind: "message", name: "GetInstanceDeployOptionsResponse", fields: [
				{rule: "repeated", type: "InstanceDeployField", name: "fields", number: 1},
			]},
			{kind: "message", name: "DeployInstanceRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "cloud_name", number: 2},
				{type: "string", name: "cloud_location", number: 3},
				{type: "string", name: "machine_type", number: 4},
				{type: "string", name: "protos_version", number: 5},
				{type: "string", name: "dev_img", number: 6},
			]},
			{kind: "message", name: "DeployInstanceResponse", fields: [
				{type: "CloudInstance", name: "instance", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
				{type: "string", name: "task_id", number: 3},
			]},
			{kind: "message", name: "RemoveInstanceRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "bool", name: "local_only", number: 2},
			]},
			{kind: "message", name: "RemoveInstanceResponse", fields: [{type: "string", name: "task_id", number: 1}]},
			{kind: "message", name: "StartInstanceRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "StartInstanceResponse", fields: [
				{type: "string", name: "task_id", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
			]},
			{kind: "message", name: "StopInstanceRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "StopInstanceResponse", fields: [
				{type: "string", name: "task_id", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
			]},
			{kind: "message", name: "GetInstanceKeyRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetInstanceKeyResponse", fields: [{type: "string", name: "key", number: 1}]},
			{kind: "message", name: "GetInstanceLogsRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetInstanceLogsResponse", fields: [{type: "string", name: "logs", number: 1}]},
			{kind: "message", name: "InitInstanceRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "ip", number: 2},
			]},
			{kind: "message", name: "InitInstanceResponse", fields: []},
			{kind: "message", name: "UpdateInstanceRequest", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "ip", number: 2},
			]},
			{kind: "message", name: "UpdateInstanceResponse", fields: []},
			{kind: "message", name: "GetNetworkStateRequest", fields: [
				{type: "string", name: "instance", number: 1},
			]},
			{kind: "message", name: "GetNetworkStateResponse", fields: [
				{type: "NetworkState", name: "state", number: 1},
			]},
			{kind: "message", name: "SetNetworkEnabledRequest", fields: [
				{type: "bool", name: "enabled", number: 1},
			]},
			{kind: "message", name: "SetNetworkEnabledResponse", fields: [
				{type: "NetworkRuntimeStatus", name: "status", number: 1},
			]},
			{kind: "message", name: "NetworkRuntimeStatus", fields: [
				{type: "bool", name: "supported", number: 1},
				{type: "bool", name: "desired_enabled", number: 2},
				{type: "bool", name: "enabled", number: 3},
				{type: "string", name: "state", number: 4},
				{type: "string", name: "message", number: 5},
				{type: "NetworkState", name: "network_state", number: 6},
			]},
			{kind: "message", name: "NetworkState", fields: [
				{type: "string", name: "module", number: 1},
				{type: "bool", name: "up", number: 2},
				{type: "string", name: "interface_name", number: 3},
				{rule: "repeated", type: "NetworkAddress", name: "addresses", number: 4},
				{rule: "repeated", type: "NetworkRoute", name: "routes", number: 5},
				{rule: "repeated", type: "WireGuardPeer", name: "wireguard_peers", number: 6},
				{rule: "repeated", type: "FirewallTable", name: "firewall_tables", number: 7},
				{rule: "repeated", type: "DNSState", name: "dns", number: 8},
				{rule: "repeated", type: "string", name: "messages", number: 9},
				{rule: "repeated", type: "NetworkInterface", name: "interfaces", number: 10},
			]},
			{kind: "message", name: "NetworkInterface", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "type", number: 2},
				{type: "int32", name: "index", number: 3},
				{type: "int32", name: "mtu", number: 4},
				{type: "bool", name: "up", number: 5},
				{type: "string", name: "master", number: 6},
				{type: "string", name: "mac_address", number: 7},
				{type: "string", name: "kind", number: 8},
			]},
			{kind: "message", name: "NetworkAddress", fields: [
				{type: "string", name: "interface_name", number: 1},
				{type: "string", name: "cidr", number: 2},
				{type: "string", name: "scope", number: 3},
			]},
			{kind: "message", name: "NetworkRoute", fields: [
				{type: "string", name: "interface_name", number: 1},
				{type: "string", name: "destination", number: 2},
				{type: "string", name: "gateway", number: 3},
				{type: "string", name: "source", number: 4},
				{type: "string", name: "family", number: 5},
				{type: "string", name: "table", number: 6},
				{type: "string", name: "protocol", number: 7},
				{type: "string", name: "scope", number: 8},
				{type: "string", name: "priority", number: 9},
				{type: "string", name: "kind", number: 10},
			]},
			{kind: "message", name: "WireGuardPeer", fields: [
				{type: "string", name: "public_key", number: 1},
				{type: "string", name: "endpoint", number: 2},
				{rule: "repeated", type: "string", name: "allowed_ips", number: 3},
				{type: "string", name: "latest_handshake", number: 4},
				{type: "uint64", name: "rx_bytes", number: 5},
				{type: "uint64", name: "tx_bytes", number: 6},
			]},
			{kind: "message", name: "FirewallTable", fields: [
				{type: "string", name: "family", number: 1},
				{type: "string", name: "name", number: 2},
				{rule: "repeated", type: "FirewallChain", name: "chains", number: 3},
			]},
			{kind: "message", name: "FirewallChain", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "type", number: 2},
				{type: "string", name: "hook", number: 3},
				{type: "string", name: "priority", number: 4},
				{rule: "repeated", type: "FirewallRule", name: "rules", number: 5},
			]},
			{kind: "message", name: "FirewallRule", fields: [
				{rule: "repeated", type: "string", name: "expressions", number: 1},
				{type: "uint64", name: "packets", number: 2},
				{type: "uint64", name: "bytes", number: 3},
			]},
			{kind: "message", name: "DNSState", fields: [
				{type: "string", name: "scope", number: 1},
				{type: "string", name: "domain", number: 2},
				{rule: "repeated", type: "string", name: "servers", number: 3},
				{type: "int32", name: "port", number: 4},
				{type: "bool", name: "active", number: 5},
				{type: "string", name: "source", number: 6},
			]},
			{kind: "message", name: "ExitRoute", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "device_id", number: 2},
				{type: "string", name: "instance_id", number: 3},
				{type: "string", name: "instance_name", number: 4},
				{type: "string", name: "public_ip", number: 5},
				{type: "string", name: "location", number: 6},
				{type: "string", name: "status", number: 7},
				{type: "string", name: "dns_server", number: 8},
				{rule: "repeated", type: "string", name: "cidrs", number: 9},
			]},
			{kind: "message", name: "GetExitRoutesRequest", fields: [
				{type: "string", name: "instance", number: 1},
			]},
			{kind: "message", name: "GetExitRoutesResponse", fields: [
				{rule: "repeated", type: "ExitRoute", name: "routes", number: 1},
			]},
			{kind: "message", name: "GetMobileTunnelConfigRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "string", name: "device_id", number: 2},
				{type: "string", name: "dns_server", number: 3},
				{rule: "repeated", type: "string", name: "cidrs", number: 4},
			]},
			{kind: "message", name: "MobileTunnelConfig", fields: [
				{type: "string", name: "config_id", number: 1},
				{type: "int64", name: "generated_at_unix", number: 2},
				{type: "string", name: "instance_id", number: 3},
				{type: "string", name: "instance_name", number: 4},
				{type: "string", name: "peer_public_key", number: 5},
				{type: "string", name: "peer_endpoint", number: 6},
				{rule: "repeated", type: "string", name: "interface_addresses", number: 7},
				{rule: "repeated", type: "string", name: "dns_servers", number: 8},
				{rule: "repeated", type: "string", name: "included_routes", number: 9},
				{rule: "repeated", type: "string", name: "excluded_routes", number: 10},
				{type: "int32", name: "mtu", number: 11},
				{rule: "repeated", type: "string", name: "allowed_ips", number: 12},
				{type: "int32", name: "persistent_keepalive_seconds", number: 13},
				{type: "string", name: "keychain_access_group", number: 14},
				{type: "string", name: "keychain_account", number: 15},
				{type: "string", name: "wireguard_private_key", number: 16},
			]},
			{kind: "message", name: "GetMobileTunnelConfigResponse", fields: [
				{type: "MobileTunnelConfig", name: "config", number: 1},
			]},
			{kind: "message", name: "GetRuntimeStateRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "bool", name: "allow_stale", number: 2},
			]},
			{kind: "message", name: "GetRuntimeStateResponse", fields: [
				{type: "RuntimeState", name: "state", number: 1},
			]},
			{kind: "message", name: "WatchChangesRequest", fields: [
				{type: "bool", name: "include_snapshot", number: 1},
				{type: "uint32", name: "heartbeat_interval_ms", number: 2},
			]},
			{kind: "message", name: "WatchChangesResponse", fields: [
				{type: "uint64", name: "sequence", number: 1},
				{rule: "repeated", type: "string", name: "table_names", number: 2},
				{type: "bool", name: "runtime_changed", number: 3},
				{type: "string", name: "reason", number: 4},
			]},
			{kind: "message", name: "Task", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "stream", number: 2},
				{type: "string", name: "subject_type", number: 3},
				{type: "string", name: "subject_id", number: 4},
				{type: "string", name: "status", number: 5},
				{type: "string", name: "title", number: 6},
				{type: "string", name: "message", number: 7},
				{type: "int32", name: "progress", number: 8},
				{type: "string", name: "payload_json", number: 9},
				{type: "string", name: "result_json", number: 10},
				{type: "string", name: "error_message", number: 11},
				{type: "int32", name: "attempts", number: 12},
				{type: "int32", name: "max_attempts", number: 13},
				{type: "string", name: "created_at", number: 14},
				{type: "string", name: "updated_at", number: 15},
				{type: "string", name: "started_at", number: 16},
				{type: "string", name: "finished_at", number: 17},
				{type: "string", name: "owner_peer_id", number: 18},
				{type: "WriteConfirmation", name: "confirmation", number: 19},
			]},
			{kind: "message", name: "TaskEvent", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "task_id", number: 2},
				{type: "string", name: "status", number: 3},
				{type: "string", name: "message", number: 4},
				{type: "int32", name: "progress", number: 5},
				{type: "string", name: "details_json", number: 6},
				{type: "string", name: "created_at", number: 7},
			]},
			{kind: "message", name: "GetTasksRequest", fields: [
				{type: "string", name: "status", number: 1},
				{type: "string", name: "stream", number: 2},
				{type: "string", name: "subject_type", number: 3},
				{type: "string", name: "subject_id", number: 4},
				{type: "int32", name: "max_results", number: 5},
				{type: "string", name: "instance", number: 6},
			]},
			{kind: "message", name: "GetTasksResponse", fields: [
				{rule: "repeated", type: "Task", name: "tasks", number: 1},
				{type: "bool", name: "truncated", number: 2},
			]},
			{kind: "message", name: "GetTaskRequest", fields: [
				{type: "string", name: "id", number: 1},
				{type: "bool", name: "include_events", number: 2},
				{type: "string", name: "instance", number: 3},
			]},
			{kind: "message", name: "GetTaskResponse", fields: [
				{type: "Task", name: "task", number: 1},
				{rule: "repeated", type: "TaskEvent", name: "events", number: 2},
			]},
			{kind: "message", name: "TaskProgressUpdate", fields: [
				{type: "string", name: "task_id", number: 1},
				{type: "string", name: "status", number: 2},
				{type: "string", name: "message", number: 3},
				{type: "int32", name: "progress", number: 4},
				{type: "string", name: "details_json", number: 5},
				{type: "string", name: "created_at", number: 6},
				{type: "bool", name: "durable", number: 7, comment: "True when the task state was saved and its local root published; this is not Swarmion event applied_durably or content durability."},
				{type: "WriteConfirmation", name: "confirmation", number: 8},
			]},
			{kind: "message", name: "WatchTaskRequest", fields: [
				{type: "string", name: "id", number: 1},
				{type: "bool", name: "include_snapshot", number: 2},
				{type: "bool", name: "include_events", number: 3},
				{type: "uint32", name: "heartbeat_interval_ms", number: 4},
			]},
			{kind: "message", name: "WatchTaskResponse", fields: [
				{type: "uint64", name: "sequence", number: 1},
				{type: "Task", name: "task", number: 2},
				{rule: "repeated", type: "TaskEvent", name: "events", number: 3},
				{type: "TaskProgressUpdate", name: "update", number: 4},
				{type: "bool", name: "heartbeat", number: 5},
			]},
			{kind: "message", name: "SetExitRouteRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "string", name: "device_id", number: 2},
				{type: "string", name: "dns_server", number: 3},
				{rule: "repeated", type: "string", name: "cidrs", number: 4},
			]},
			{kind: "message", name: "SetExitRouteResponse", fields: [
				{type: "ExitRoute", name: "route", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
			]},
			{kind: "message", name: "ClearExitRouteRequest", fields: [
				{type: "string", name: "device_id", number: 1},
			]},
			{kind: "message", name: "ClearExitRouteResponse", fields: [{type: "WriteConfirmation", name: "confirmation", number: 1}]},
			{kind: "message", name: "RuntimeState", reserved_numbers: [11], reserved_names: ["connected_peers"], fields: [
				{type: "string", name: "peer_id", number: 1},
				{type: "string", name: "manifest_digest", number: 2},
				{type: "string", name: "checkpoint_root_hash", number: 3},
				{type: "string", name: "tentative_root_hash", number: 4},
				{type: "string", name: "protocol_checkpoint_root_hash", number: 5},
				{type: "string", name: "durable_main_root_hash", number: 6},
				{rule: "repeated", type: "string", name: "state_providers", number: 10},
				{type: "string", name: "fatal_state", number: 12},
				{type: "bool", name: "runtime_refresh_pending", number: 13},
				{type: "string", name: "runtime_refresh_last_error", number: 14},
				{type: "bool", name: "runtime_checkpoint_pending", number: 15},
				{type: "string", name: "runtime_checkpoint_last_error", number: 16},
				{type: "string", name: "runtime_materialization_policy", number: 17},
				{rule: "repeated", type: "RuntimePeerStatus", name: "peer_statuses", number: 18},
				{rule: "repeated", type: "RuntimeCompatibility", name: "compatibility", number: 19},
				{rule: "repeated", type: "string", name: "content_sync_trace", number: 20},
				{type: "string", name: "protocol_checkpoint_digest", number: 24},
				{type: "string", name: "read_consistency", number: 25},
				{type: "string", name: "read_error", number: 26},
				{type: "uint64", name: "event_receipt_content_dissent_observations", number: 27, comment: "Exact-event content_dissent observations recorded by this backend process."},
				{rule: "repeated", type: "string", name: "routed_peers", number: 28, comment: "Swarmion peers for which the application-owned transport has a route."},
				{rule: "repeated", type: "string", name: "participating_peers", number: 29, comment: "Routed peers participating in this Swarmion database scope."},
				{rule: "repeated", type: "string", name: "logical_peers", number: 30, comment: "The bounded Swarmion messaging overlay. This is not physical connectivity."},
				{type: "int32", name: "logical_peer_target", number: 31},
				{rule: "repeated", type: "string", name: "physical_connected_peers", number: 32, comment: "Peers with a live connection on the application-owned physical host."},
				{type: "string", name: "os_version", number: 33},
				{type: "string", name: "os_active_slot", number: 34},
				{type: "bool", name: "os_boot_committed", number: 35},
				{type: "string", name: "os_verity_root_hash", number: 36},
			]},
			{kind: "message", name: "RuntimePeerStatus", reserved_numbers: [2, 3], reserved_names: ["connected", "dialable"], fields: [
				{type: "string", name: "peer_id", number: 1},
				{type: "bool", name: "state_provider", number: 4},
				{type: "bool", name: "compatible", number: 7},
				{type: "bool", name: "incompatible", number: 8},
				{type: "bool", name: "ignored", number: 9},
				{type: "bool", name: "relay_only", number: 10},
				{rule: "repeated", type: "string", name: "addresses", number: 11},
				{type: "map<string, string>", name: "last_dial_errors", number: 12},
				{type: "string", name: "reason", number: 13},
				{type: "int32", name: "replication_priority", number: 14},
				{type: "string", name: "replication_device_class", number: 15},
				{type: "bool", name: "routed", number: 16},
				{type: "bool", name: "participating", number: 17},
				{type: "bool", name: "logical", number: 18},
				{type: "bool", name: "physical_connected", number: 19},
				{type: "int64", name: "last_routed_at_unix_nano", number: 20},
			]},
			{kind: "message", name: "RuntimeCompatibility", fields: [
				{type: "string", name: "peer_id", number: 1},
				{type: "string", name: "local_digest", number: 2},
				{type: "string", name: "remote_digest", number: 3},
				{type: "bool", name: "compatible", number: 4},
				{type: "bool", name: "blocking", number: 5},
				{type: "string", name: "reason", number: 6},
			]},
			{kind: "message", name: "CloudImage", fields: [
				{type: "string", name: "provider", number: 1},
				{type: "string", name: "url", number: 2},
				{type: "string", name: "digest", number: 3},
				{type: "int64", name: "release_date", number: 4},
			]},
			{kind: "message", name: "ProvisionerImage", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "location", number: 3},
				{type: "string", name: "logical_name", number: 4},
				{type: "string", name: "date_suffix", number: 5},
				{type: "int64", name: "updated_at_unix", number: 6},
				{type: "bool", name: "canonical", number: 7},
			]},
			{kind: "message", name: "Release", fields: [
				{type: "map<string, CloudImage>", name: "cloud_images", number: 1},
				{type: "string", name: "version", number: 2},
				{type: "string", name: "description", number: 3},
				{type: "int64", name: "release_date", number: 4},
			]},
			{kind: "message", name: "GetProtosdReleasesRequest", fields: []},
			{kind: "message", name: "GetProtosdReleasesResponse", fields: [{rule: "repeated", type: "Release", name: "releases", number: 1}]},
			{kind: "message", name: "GetProvisionerImagesRequest", fields: [{type: "string", name: "name", number: 1}]},
			{kind: "message", name: "GetProvisionerImagesResponse", fields: [{type: "map<string, ProvisionerImage>", name: "images", number: 1}]},
			{kind: "message", name: "UploadProvisionerImageRequest", fields: [
				{type: "string", name: "image_path", number: 1},
				{type: "string", name: "image_name", number: 2},
				{type: "string", name: "provisioner_name", number: 3},
				{type: "string", name: "location", number: 4},
				{type: "int32", name: "timeout", number: 5},
			]},
			{kind: "message", name: "UploadProvisionerImageResponse", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "task_id", number: 2},
			]},
			{kind: "message", name: "RemoveProvisionerImageRequest", fields: [
				{type: "string", name: "image_name", number: 1},
				{type: "string", name: "provisioner_name", number: 2},
				{type: "string", name: "location", number: 3},
			]},
			{kind: "message", name: "RemoveProvisionerImageResponse", fields: []},
			{kind: "message", name: "ImageContentDescriptor", fields: [
				{type: "string", name: "media_type", number: 1},
				{type: "string", name: "digest", number: 2},
				{type: "uint64", name: "size_bytes", number: 3},
				{type: "string", name: "platform", number: 4},
				{type: "map<string, string>", name: "annotations", number: 5},
			]},
			{kind: "message", name: "GetInstanceImageRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "string", name: "image_ref", number: 2},
				{type: "bool", name: "include_content", number: 3},
			]},
			{kind: "message", name: "GetInstanceImageResponse", fields: [
				{type: "bool", name: "found", number: 1},
				{type: "string", name: "image_ref", number: 2},
				{type: "string", name: "target_digest", number: 3},
				{type: "string", name: "platform", number: 4},
				{type: "map<string, string>", name: "labels", number: 5},
				{type: "bool", name: "has_content", number: 6},
				{type: "ImageContentDescriptor", name: "target", number: 7},
				{rule: "repeated", type: "ImageContentDescriptor", name: "descriptors", number: 8},
			]},
			{kind: "message", name: "UploadInstanceImageArchiveRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "string", name: "archive_path", number: 2},
				{type: "string", name: "image_ref", number: 3},
			]},
			{kind: "message", name: "UploadInstanceImageArchiveResponse", fields: [
				{type: "string", name: "task_id", number: 1},
			]},
			{kind: "message", name: "CoreEndpoint", fields: [
				{type: "string", name: "kind", number: 1},
				{type: "string", name: "address", number: 2},
				{type: "bool", name: "active", number: 3},
				{type: "string", name: "message", number: 4},
			]},
			{kind: "message", name: "HostAgentConnectionStatus", fields: [
				{type: "bool", name: "connected", number: 1},
				{type: "string", name: "socket", number: 2},
				{type: "string", name: "message", number: 3},
			]},
			{kind: "message", name: "SystemStatus", fields: [
				{type: "string", name: "core_status", number: 1},
				{type: "string", name: "work_dir", number: 2},
				{type: "string", name: "capabilities", number: 3},
				{type: "int32", name: "p2p_port", number: 4},
				{rule: "repeated", type: "CoreEndpoint", name: "endpoints", number: 5},
				{type: "HostAgentConnectionStatus", name: "host_agent", number: 6},
				{type: "bool", name: "network_enabled", number: 7},
				{type: "bool", name: "host_agent_supported", number: 8},
				{type: "NetworkRuntimeStatus", name: "network", number: 9},
			]},
			{kind: "message", name: "GetSystemStatusRequest", fields: []},
			{kind: "message", name: "GetSystemStatusResponse", fields: [
				{type: "SystemStatus", name: "status", number: 1},
			]},
			{kind: "message", name: "OverviewMachine", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "provider", number: 2},
				{type: "string", name: "cloud_type", number: 3},
				{type: "string", name: "location", number: 4},
				{type: "string", name: "state", number: 5},
				{type: "string", name: "admin_api", number: 6},
				{type: "bool", name: "sync_routed", number: 7},
				{type: "string", name: "public_ip", number: 8},
				{type: "bool", name: "exit_capable", number: 9},
				{type: "bool", name: "is_exit_route", number: 10},
				{type: "bool", name: "local", number: 11},
				{rule: "repeated", type: "string", name: "apps", number: 12},
			]},
			{kind: "message", name: "Overview", fields: [
				{type: "string", name: "organisation_name", number: 1},
				{rule: "repeated", type: "OverviewMachine", name: "machines", number: 2},
				{rule: "repeated", type: "App", name: "apps", number: 3},
				{type: "int32", name: "devices_total", number: 4},
				{type: "int32", name: "tasks_running", number: 5},
				{type: "string", name: "exit_route_machine", number: 6},
				{type: "bool", name: "network_up", number: 7},
				{type: "string", name: "network_message", number: 8},
				{type: "int32", name: "peers_routed", number: 9},
				{type: "int32", name: "peers_total", number: 10},
				{type: "string", name: "head_commit", number: 11},
				{type: "int32", name: "people_total", number: 12},
				{type: "int32", name: "devices_online", number: 13},
				{type: "uint64", name: "epoch_seq", number: 14},
				{type: "int32", name: "resilience_score", number: 15},
				{type: "string", name: "resilience_headline", number: 16},
				{type: "int64", name: "swarmfs_bytes", number: 17},
				{type: "int32", name: "pending_approvals", number: 18},
			]},
			{kind: "message", name: "ErrorDetail", fields: [
				{type: "string", name: "code", number: 1},
				{type: "string", name: "title", number: 2},
				{type: "string", name: "hint", number: 3},
			]},
			{kind: "message", name: "GetOverviewRequest", fields: []},
			{kind: "message", name: "GetOverviewResponse", fields: [
				{type: "Overview", name: "overview", number: 1},
			]},
			{kind: "message", name: "StartHostAgentRequest", fields: []},
			{kind: "message", name: "StartHostAgentResponse", fields: [
				{type: "HostAgentConnectionStatus", name: "status", number: 1},
			]},
			{kind: "message", name: "StopHostAgentRequest", fields: []},
			{kind: "message", name: "StopHostAgentResponse", fields: [
				{type: "HostAgentConnectionStatus", name: "status", number: 1},
			]},
			{kind: "message", name: "Commit", fields: [
				{type: "string", name: "hash", number: 1},
				{type: "string", name: "committer", number: 2},
				{type: "string", name: "message", number: 3},
				{rule: "repeated", type: "string", name: "states", number: 4},
				{type: "int64", name: "date_unix", number: 5},
				{rule: "repeated", type: "string", name: "parent_hashes", number: 6},
				{rule: "repeated", type: "string", name: "refs", number: 7},
				{type: "string", name: "root_hash", number: 8},
				{type: "uint64", name: "epoch_seq", number: 9},
				{type: "string", name: "epoch_id", number: 10},
				{type: "string", name: "write_id", number: 11},
				{type: "string", name: "author_id", number: 12},
				{type: "int32", name: "replicated_peers", number: 13},
			]},
			{kind: "message", name: "CommitGraphRelation", fields: [
				{type: "string", name: "parent_hash", number: 1},
				{type: "int32", name: "parent_row", number: 2},
				{type: "int32", name: "from_lane", number: 3},
				{type: "int32", name: "to_lane", number: 4},
				{type: "bool", name: "visible", number: 5},
			]},
			{kind: "message", name: "CommitGraphItem", fields: [
				{type: "Commit", name: "commit", number: 1},
				{type: "int32", name: "row", number: 2},
				{type: "int32", name: "lane", number: 3},
				{rule: "repeated", type: "int32", name: "active_lanes", number: 4},
				{rule: "repeated", type: "CommitGraphRelation", name: "relations", number: 5},
			]},
			{kind: "message", name: "CommitGraph", fields: [
				{rule: "repeated", type: "CommitGraphItem", name: "items", number: 1},
				{type: "int32", name: "lane_count", number: 2},
			]},
			{kind: "message", name: "GetLocalCommitsRequest", fields: []},
			{kind: "message", name: "GetLocalCommitsResponse", fields: [
				{rule: "repeated", type: "Commit", name: "commits", number: 1},
				{type: "CommitGraph", name: "graph", number: 2},
			]},
			{kind: "message", name: "GetRemoteCommitsRequest", fields: [{type: "string", name: "remote", number: 1}]},
			{kind: "message", name: "GetRemoteCommitsResponse", fields: [
				{rule: "repeated", type: "Commit", name: "commits", number: 1},
				{type: "CommitGraph", name: "graph", number: 2},
			]},
			{kind: "message", name: "CommitDiffValue", fields: [
				{type: "string", name: "value", number: 1},
				{type: "bool", name: "is_null", number: 2},
			]},
			{kind: "message", name: "CommitDiffField", fields: [
				{type: "string", name: "name", number: 1},
				{type: "CommitDiffValue", name: "before", number: 2},
				{type: "CommitDiffValue", name: "after", number: 3},
				{type: "string", name: "before_cue", number: 4},
				{type: "string", name: "after_cue", number: 5},
				{type: "bool", name: "changed", number: 6},
			]},
			{kind: "message", name: "CommitDiffRow", fields: [
				{type: "string", name: "change_type", number: 1},
				{type: "string", name: "key", number: 2},
				{rule: "repeated", type: "CommitDiffField", name: "fields", number: 3},
				{type: "string", name: "before_cue", number: 4},
				{type: "string", name: "after_cue", number: 5},
				{type: "string", name: "cue", number: 6},
			]},
			{kind: "message", name: "CommitDiffTable", fields: [
				{type: "string", name: "name", number: 1},
				{rule: "repeated", type: "CommitDiffRow", name: "rows", number: 2},
				{type: "string", name: "cue", number: 3},
			]},
			{kind: "message", name: "CommitDiffTaskContext", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "stream", number: 2},
				{type: "string", name: "subject_type", number: 3},
				{type: "string", name: "subject_id", number: 4},
				{type: "string", name: "owner_peer_id", number: 5},
				{type: "string", name: "status", number: 6},
				{type: "string", name: "title", number: 7},
				{type: "string", name: "message", number: 8},
				{type: "int32", name: "progress", number: 9},
				{rule: "repeated", type: "string", name: "change_sources", number: 10},
				{type: "int32", name: "event_count", number: 11},
				{type: "string", name: "summary", number: 12},
			]},
			{kind: "message", name: "CommitDiff", fields: [
				{type: "string", name: "base_hash", number: 1},
				{type: "string", name: "target_hash", number: 2},
				{rule: "repeated", type: "CommitDiffTable", name: "tables", number: 3},
				{type: "string", name: "cue", number: 4},
				{type: "bool", name: "truncated", number: 5},
				{type: "string", name: "message", number: 6},
				{type: "string", name: "unified_diff", number: 7},
				{rule: "repeated", type: "CommitDiffTaskContext", name: "related_tasks", number: 8},
				{type: "string", name: "sql", number: 9},
			]},
			{kind: "message", name: "GetCommitDiffRequest", fields: [
				{type: "string", name: "commit_hash", number: 1},
				{type: "string", name: "base_hash", number: 2},
				{type: "string", name: "remote", number: 3},
			]},
			{kind: "message", name: "GetCommitDiffResponse", fields: [
				{type: "CommitDiff", name: "diff", number: 1},
			]},
			{kind: "message", name: "SqlCell", fields: [
				{type: "string", name: "value", number: 1},
				{type: "bool", name: "is_null", number: 2},
			]},
			{kind: "message", name: "SqlRow", fields: [
				{rule: "repeated", type: "SqlCell", name: "cells", number: 1},
			]},
			{kind: "message", name: "ExecuteSqlRequest", fields: [
				{type: "string", name: "sql", number: 1},
				{type: "int32", name: "max_rows", number: 2},
				{type: "string", name: "as_of_commit", number: 3},
			]},
			{kind: "message", name: "ExecuteSqlResponse", fields: [
				{rule: "repeated", type: "string", name: "columns", number: 1},
				{rule: "repeated", type: "SqlRow", name: "rows", number: 2},
				{type: "int64", name: "rows_affected", number: 3},
				{type: "bool", name: "truncated", number: 4},
				{type: "string", name: "message", number: 5},
				{type: "string", name: "as_of_commit", number: 6},
			]},
			{kind: "message", name: "CreateEpochCheckpointRequest", fields: []},
			{kind: "message", name: "CreateEpochCheckpointResponse", fields: [
				{type: "uint64", name: "epoch_seq", number: 1},
				{type: "string", name: "epoch_id", number: 2},
				{type: "string", name: "genesis_commit", number: 3},
				{type: "string", name: "genesis_root", number: 4},
			]},
			{kind: "message", name: "Space", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "kind", number: 3},
				{type: "string", name: "color", number: 4},
				{type: "string", name: "swarmfs_scope", number: 5},
				{type: "string", name: "swarmfs_namespace", number: 6},
				{type: "string", name: "description", number: 7},
				{type: "string", name: "created_at", number: 8},
			]},
			{kind: "message", name: "ListSpacesRequest", fields: []},
			{kind: "message", name: "ListSpacesResponse", fields: [
				{rule: "repeated", type: "Space", name: "spaces", number: 1},
			]},
			{kind: "message", name: "CreateSpaceRequest", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "kind", number: 2},
				{type: "string", name: "color", number: 3},
				{type: "string", name: "description", number: 4},
			]},
			{kind: "message", name: "CreateSpaceResponse", fields: [
				{type: "Space", name: "space", number: 1},
			]},
			{kind: "message", name: "SpaceFileEntry", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "path", number: 3},
				{type: "bool", name: "is_dir", number: 4},
				{type: "uint64", name: "size_bytes", number: 5},
				{type: "int64", name: "mod_time_unix", number: 6},
				{type: "string", name: "logical_hash", number: 7},
				{type: "bool", name: "pinned_offline", number: 8},
				{type: "string", name: "sync_state", number: 9},
			]},
			{kind: "message", name: "ListSpaceFilesRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
			]},
			{kind: "message", name: "ListSpaceFilesResponse", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
				{rule: "repeated", type: "SpaceFileEntry", name: "entries", number: 3},
			]},
			{kind: "message", name: "ReadSpaceFileRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
			]},
			{kind: "message", name: "ReadSpaceFileResponse", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
				{type: "bytes", name: "content", number: 3},
				{type: "uint64", name: "size_bytes", number: 4},
				{type: "string", name: "logical_hash", number: 5},
				{type: "string", name: "commit_hash", number: 6},
			]},
			{kind: "message", name: "WriteSpaceFileRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
				{type: "bytes", name: "content", number: 3},
				{type: "string", name: "message", number: 4},
			]},
			{kind: "message", name: "WriteSpaceFileResponse", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
				{type: "uint64", name: "size_bytes", number: 3},
				{type: "string", name: "logical_hash", number: 4},
				{type: "string", name: "commit_hash", number: 5},
			]},
			{kind: "message", name: "CreateSpaceFolderRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
			]},
			{kind: "message", name: "CreateSpaceFolderResponse", fields: []},
			{kind: "message", name: "DeleteSpaceFileRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
			]},
			{kind: "message", name: "DeleteSpaceFileResponse", fields: []},
			{kind: "message", name: "SetFilePinPolicyRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
				{type: "bool", name: "pinned", number: 3},
			]},
			{kind: "message", name: "SetFilePinPolicyResponse", fields: []},
			{kind: "message", name: "CreateFileShareLinkRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "path", number: 2},
			]},
			{kind: "message", name: "CreateFileShareLinkResponse", fields: [
				{type: "string", name: "capability_uri", number: 1},
			]},
			{kind: "message", name: "StorageSummary", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "scope", number: 2},
				{type: "string", name: "namespace", number: 3},
				{type: "string", name: "head_commit", number: 4},
				{type: "string", name: "tree_root", number: 5},
				{type: "int64", name: "blob_store_bytes", number: 6},
				{type: "int32", name: "mounted_spaces", number: 7},
				{type: "int32", name: "pinned_paths", number: 8},
				{type: "uint64", name: "reads", number: 9},
				{type: "uint64", name: "writes", number: 10},
				{type: "string", name: "cipher", number: 11},
				{type: "bool", name: "healthy", number: 12},
			]},
			{kind: "message", name: "GetStorageSummaryRequest", fields: [
				{type: "string", name: "space_id", number: 1},
			]},
			{kind: "message", name: "GetStorageSummaryResponse", fields: [
				{type: "StorageSummary", name: "summary", number: 1},
			]},
			{kind: "message", name: "ContinuityCopy", fields: [
				{type: "string", name: "name", number: 1},
				{type: "string", name: "kind", number: 2},
				{type: "string", name: "location", number: 3},
				{type: "string", name: "status", number: 4},
				{type: "string", name: "detail", number: 5},
				{type: "string", name: "last_check", number: 6},
			]},
			{kind: "message", name: "ContinuitySnapshot", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "space_id", number: 2},
				{type: "string", name: "target_kind", number: 3},
				{type: "string", name: "label", number: 4},
				{type: "string", name: "commit_hash", number: 5},
				{type: "string", name: "root_hash", number: 6},
				{type: "string", name: "swarmfs_ref", number: 7},
				{type: "int64", name: "size_bytes", number: 8},
				{type: "string", name: "verified_at", number: 9},
				{type: "string", name: "status", number: 10},
				{type: "string", name: "created_at", number: 11},
			]},
			{kind: "message", name: "ContinuityStatus", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "space_name", number: 2},
				{type: "int32", name: "resilience_score", number: 3},
				{type: "string", name: "headline", number: 4},
				{type: "string", name: "summary", number: 5},
				{type: "uint64", name: "epoch_seq", number: 6},
				{type: "string", name: "epoch_id", number: 7},
				{type: "int32", name: "archived_epochs", number: 8},
				{type: "string", name: "head_commit", number: 9},
				{type: "int64", name: "swarmfs_bytes", number: 10},
				{type: "bool", name: "swarmfs_healthy", number: 11},
				{type: "string", name: "swarmfs_cipher", number: 12},
				{type: "int32", name: "vault_sealed_secrets", number: 13},
				{type: "int32", name: "cedar_members", number: 14},
				{type: "int32", name: "cedar_policies", number: 15},
				{type: "int32", name: "responsive_peers", number: 16},
				{rule: "repeated", type: "ContinuityCopy", name: "copies", number: 17},
				{rule: "repeated", type: "ContinuitySnapshot", name: "snapshots", number: 18},
			]},
			{kind: "message", name: "GetContinuityStatusRequest", fields: [
				{type: "string", name: "space_id", number: 1},
			]},
			{kind: "message", name: "GetContinuityStatusResponse", fields: [
				{type: "ContinuityStatus", name: "status", number: 1},
			]},
			{kind: "message", name: "CreateContinuitySnapshotRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "label", number: 2},
			]},
			{kind: "message", name: "CreateContinuitySnapshotResponse", fields: [
				{type: "ContinuitySnapshot", name: "snapshot", number: 1},
			]},
			{kind: "message", name: "AppCatalogItem", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "category", number: 3},
				{type: "string", name: "mode", number: 4},
				{type: "string", name: "summary", number: 5},
				{type: "string", name: "installer_ref", number: 6},
				{type: "int32", name: "web_port", number: 7},
				{type: "bool", name: "persistence", number: 8},
				{rule: "repeated", type: "string", name: "permissions", number: 9},
				{type: "string", name: "manifest_cue", number: 10},
			]},
			{kind: "message", name: "ListAppCatalogRequest", fields: []},
			{kind: "message", name: "ListAppCatalogResponse", fields: [
				{rule: "repeated", type: "AppCatalogItem", name: "items", number: 1},
			]},
			{kind: "message", name: "AppGrant", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "app_id", number: 2},
				{type: "string", name: "space_id", number: 3},
				{type: "string", name: "subject_kind", number: 4},
				{type: "string", name: "subject_id", number: 5},
				{type: "string", name: "capability", number: 6},
				{type: "string", name: "granted_by", number: 7},
				{type: "string", name: "created_at", number: 8},
			]},
			{kind: "message", name: "ListAppGrantsRequest", fields: [
				{type: "string", name: "app_id", number: 1},
			]},
			{kind: "message", name: "ListAppGrantsResponse", fields: [
				{rule: "repeated", type: "AppGrant", name: "grants", number: 1},
			]},
			{kind: "message", name: "SetAppGrantRequest", fields: [
				{type: "string", name: "app_id", number: 1},
				{type: "string", name: "space_id", number: 2},
				{type: "string", name: "subject_kind", number: 3},
				{type: "string", name: "subject_id", number: 4},
				{type: "string", name: "capability", number: 5},
			]},
			{kind: "message", name: "SetAppGrantResponse", fields: [
				{type: "AppGrant", name: "grant", number: 1},
			]},
			{kind: "message", name: "RevokeAppGrantRequest", fields: [
				{type: "string", name: "grant_id", number: 1},
			]},
			{kind: "message", name: "RevokeAppGrantResponse", fields: []},
			{kind: "message", name: "Persona", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "space_id", number: 2},
				{type: "string", name: "name", number: 3},
				{type: "string", name: "role", number: 4},
				{type: "string", name: "description", number: 5},
				{type: "string", name: "host_machine_id", number: 6},
				{type: "string", name: "autonomy_tier", number: 7},
				{type: "string", name: "public_key", number: 8},
				{type: "string", name: "status", number: 9},
				{type: "string", name: "created_at", number: 10},
			]},
			{kind: "message", name: "ListPersonasRequest", fields: [
				{type: "string", name: "space_id", number: 1},
			]},
			{kind: "message", name: "ListPersonasResponse", fields: [
				{rule: "repeated", type: "Persona", name: "personas", number: 1},
			]},
			{kind: "message", name: "CreatePersonaRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "name", number: 2},
				{type: "string", name: "role", number: 3},
				{type: "string", name: "description", number: 4},
				{type: "string", name: "autonomy_tier", number: 5},
				{type: "string", name: "host_machine_id", number: 6},
			]},
			{kind: "message", name: "CreatePersonaResponse", fields: [
				{type: "Persona", name: "persona", number: 1},
			]},
			{kind: "message", name: "UpdatePersonaAutonomyRequest", fields: [
				{type: "string", name: "persona_id", number: 1},
				{type: "string", name: "autonomy_tier", number: 2},
			]},
			{kind: "message", name: "UpdatePersonaAutonomyResponse", fields: [
				{type: "Persona", name: "persona", number: 1},
			]},
			{kind: "message", name: "ChatThread", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "space_id", number: 2},
				{type: "string", name: "title", number: 3},
				{type: "string", name: "kind", number: 4},
				{type: "string", name: "persona_id", number: 5},
				{type: "bool", name: "pinned", number: 6},
				{type: "string", name: "updated_at", number: 7},
				{type: "string", name: "created_at", number: 8},
			]},
			{kind: "message", name: "ChatTraceEntry", fields: [
				{type: "string", name: "tool", number: 1},
				{type: "string", name: "detail", number: 2},
				{type: "string", name: "status", number: 3},
			]},
			{kind: "message", name: "ChatMessage", fields: [
				{type: "string", name: "id", number: 1},
				{type: "string", name: "thread_id", number: 2},
				{type: "string", name: "space_id", number: 3},
				{type: "string", name: "author_kind", number: 4},
				{type: "string", name: "author_id", number: 5},
				{type: "string", name: "author_name", number: 6},
				{type: "string", name: "author_device", number: 7},
				{type: "string", name: "summary", number: 8},
				{rule: "repeated", type: "string", name: "plan_steps", number: 9},
				{rule: "repeated", type: "ChatTraceEntry", name: "trace", number: 10},
				{type: "string", name: "approval_status", number: 11},
				{type: "string", name: "approval_title", number: 12},
				{type: "string", name: "write_event_id", number: 13},
				{type: "int32", name: "replicated_peers", number: 14},
				{type: "string", name: "created_at", number: 15},
			]},
			{kind: "message", name: "ListChatThreadsRequest", fields: [
				{type: "string", name: "space_id", number: 1},
			]},
			{kind: "message", name: "ListChatThreadsResponse", fields: [
				{rule: "repeated", type: "ChatThread", name: "threads", number: 1},
			]},
			{kind: "message", name: "CreateChatThreadRequest", fields: [
				{type: "string", name: "space_id", number: 1},
				{type: "string", name: "title", number: 2},
				{type: "string", name: "kind", number: 3},
				{type: "string", name: "persona_id", number: 4},
			]},
			{kind: "message", name: "CreateChatThreadResponse", fields: [
				{type: "ChatThread", name: "thread", number: 1},
			]},
			{kind: "message", name: "ListChatMessagesRequest", fields: [
				{type: "string", name: "thread_id", number: 1},
			]},
			{kind: "message", name: "ListChatMessagesResponse", fields: [
				{rule: "repeated", type: "ChatMessage", name: "messages", number: 1},
			]},
			{kind: "message", name: "SendChatMessageRequest", fields: [
				{type: "string", name: "thread_id", number: 1},
				{type: "string", name: "text", number: 2},
			]},
			{kind: "message", name: "SendChatMessageResponse", fields: [
				{type: "ChatMessage", name: "user_message", number: 1},
				{type: "ChatMessage", name: "reply_message", number: 2},
			]},
			{kind: "message", name: "ResolveChatApprovalRequest", fields: [
				{type: "string", name: "message_id", number: 1},
				{type: "bool", name: "approve", number: 2},
			]},
			{kind: "message", name: "ResolveChatApprovalResponse", fields: [
				{type: "ChatMessage", name: "outcome_message", number: 1},
			]},
			{kind: "message", name: "SetInstanceOSVersionRequest", fields: [
				{type: "string", name: "instance", number: 1},
				{type: "string", name: "desired_os_version", number: 2},
				{type: "string", name: "os_release_url", number: 3},
			]},
			{kind: "message", name: "SetInstanceOSVersionResponse", fields: [
				{rule: "repeated", type: "string", name: "updated_instance_ids", number: 1},
				{type: "WriteConfirmation", name: "confirmation", number: 2},
			]},
			{kind: "message", name: "PublishOSReleaseRequest", fields: [
				{type: "string", name: "meta_path", number: 1},
				{type: "string", name: "priv_key_path", number: 2},
				{type: "bool", name: "copy_chunks", number: 3},
			]},
			{kind: "message", name: "PublishOSReleaseResponse", fields: [
				{type: "string", name: "version", number: 1},
				{type: "string", name: "arch", number: 2},
				{type: "string", name: "signer_public_key", number: 3},
				{type: "string", name: "verity_root_hash", number: 4},
				{type: "uint64", name: "slot_total_bytes", number: 5},
				{type: "uint64", name: "uki_total_bytes", number: 6},
			]},
			{kind: "message", name: "WriteConfirmation", fields: [
				{type: "string", name: "stage", number: 1, comment: "Strongest observed boundary: no_change, local_accepted, or other_peer_available."},
				{type: "string", name: "event_id", number: 2},
				{type: "string", name: "published_root_hash", number: 3},
				{type: "int32", name: "required_other_peers", number: 4},
				{type: "int32", name: "confirmed_other_peers", number: 5},
				{type: "bool", name: "availability_pending", number: 6, comment: "The mutation was accepted, but exact other-peer retention was not proved before returning; do not replay it."},
				{type: "string", name: "candidate_scope", number: 7, comment: "How eligible peers were selected for this observation."},
				{rule: "repeated", type: "string", name: "eligible_peer_ids", number: 8, comment: "Topology candidates at the observation boundary; this is not receipt evidence."},
				{type: "bool", name: "no_current_eligible_peers", number: 9, comment: "Weak local-only outcome; this does not prove other-peer availability."},
				{type: "string", name: "reason_code", number: 10, comment: "Stable machine-readable status reason."},
			]},
		]
	}
}

lineage: {
	name: "protos.client_api"
	schemas: [{
		version: [0, 1]
		schema: {
			InitRequest?:                        #InitRequest
			InitResponse?:                       #InitResponse
			UserDevice?:                         #UserDevice
			GetUserDevicesRequest?:              #GetUserDevicesRequest
			GetUserDevicesResponse?:             #GetUserDevicesResponse
			GetUserInfoRequest?:                 #GetUserInfoRequest
			GetUserInfoResponse?:                #GetUserInfoResponse
			Organisation?:                       #Organisation
			ListOrganisationsRequest?:           #ListOrganisationsRequest
			ListOrganisationsResponse?:          #ListOrganisationsResponse
			StartDeviceInviteRequest?:           #StartDeviceInviteRequest
			StartDeviceInviteResponse?:          #StartDeviceInviteResponse
			NearbyOrganisation?:                 #NearbyOrganisation
			ListNearbyOrganisationsRequest?:     #ListNearbyOrganisationsRequest
			ListNearbyOrganisationsResponse?:    #ListNearbyOrganisationsResponse
			JoinOrganisationRequest?:            #JoinOrganisationRequest
			JoinOrganisationResponse?:           #JoinOrganisationResponse
			GetLocalSSHKeyRequest?:              #GetLocalSSHKeyRequest
			GetLocalSSHKeyResponse?:             #GetLocalSSHKeyResponse
			WriteConfirmation?:                  #WriteConfirmation
			App?:                                #App
			GetAppsRequest?:                     #GetAppsRequest
			GetAppsResponse?:                    #GetAppsResponse
			CreateAppRequest?:                   #CreateAppRequest
			CreateAppResponse?:                  #CreateAppResponse
			StartAppRequest?:                    #StartAppRequest
			StartAppResponse?:                   #StartAppResponse
			StopAppRequest?:                     #StopAppRequest
			StopAppResponse?:                    #StopAppResponse
			RemoveAppRequest?:                   #RemoveAppRequest
			RemoveAppResponse?:                  #RemoveAppResponse
			GetAppLogsRequest?:                  #GetAppLogsRequest
			GetAppLogsResponse?:                 #GetAppLogsResponse
			ProvisionerMachineSpec?:             #ProvisionerMachineSpec
			ProvisionerType?:                    #ProvisionerType
			Provisioner?:                        #Provisioner
			GetSupportedProvisionersRequest?:    #GetSupportedProvisionersRequest
			GetSupportedProvisionersResponse?:   #GetSupportedProvisionersResponse
			GetProvisionersRequest?:             #GetProvisionersRequest
			GetProvisionersResponse?:            #GetProvisionersResponse
			GetProvisionerRequest?:              #GetProvisionerRequest
			GetProvisionerResponse?:             #GetProvisionerResponse
			AddProvisionerRequest?:              #AddProvisionerRequest
			AddProvisionerResponse?:             #AddProvisionerResponse
			RemoveProvisionerRequest?:           #RemoveProvisionerRequest
			RemoveProvisionerResponse?:          #RemoveProvisionerResponse
			CloudInstance?:                      #CloudInstance
			GetInstancesRequest?:                #GetInstancesRequest
			GetInstancesResponse?:               #GetInstancesResponse
			GetInstanceRequest?:                 #GetInstanceRequest
			GetInstanceResponse?:                #GetInstanceResponse
			InstanceDeployFieldOption?:          #InstanceDeployFieldOption
			InstanceDeployField?:                #InstanceDeployField
			GetInstanceDeployOptionsRequest?:    #GetInstanceDeployOptionsRequest
			GetInstanceDeployOptionsResponse?:   #GetInstanceDeployOptionsResponse
			DeployInstanceRequest?:              #DeployInstanceRequest
			DeployInstanceResponse?:             #DeployInstanceResponse
			RemoveInstanceRequest?:              #RemoveInstanceRequest
			RemoveInstanceResponse?:             #RemoveInstanceResponse
			StartInstanceRequest?:               #StartInstanceRequest
			StartInstanceResponse?:              #StartInstanceResponse
			StopInstanceRequest?:                #StopInstanceRequest
			StopInstanceResponse?:               #StopInstanceResponse
			GetInstanceKeyRequest?:              #GetInstanceKeyRequest
			GetInstanceKeyResponse?:             #GetInstanceKeyResponse
			GetInstanceLogsRequest?:             #GetInstanceLogsRequest
			GetInstanceLogsResponse?:            #GetInstanceLogsResponse
			InitInstanceRequest?:                #InitInstanceRequest
			InitInstanceResponse?:               #InitInstanceResponse
			UpdateInstanceRequest?:              #UpdateInstanceRequest
			UpdateInstanceResponse?:             #UpdateInstanceResponse
			GetNetworkStateRequest?:             #GetNetworkStateRequest
			GetNetworkStateResponse?:            #GetNetworkStateResponse
			SetNetworkEnabledRequest?:           #SetNetworkEnabledRequest
			SetNetworkEnabledResponse?:          #SetNetworkEnabledResponse
			NetworkRuntimeStatus?:               #NetworkRuntimeStatus
			NetworkState?:                       #NetworkState
			NetworkInterface?:                   #NetworkInterface
			NetworkAddress?:                     #NetworkAddress
			NetworkRoute?:                       #NetworkRoute
			WireGuardPeer?:                      #WireGuardPeer
			FirewallTable?:                      #FirewallTable
			FirewallChain?:                      #FirewallChain
			FirewallRule?:                       #FirewallRule
			DNSState?:                           #DNSState
			ExitRoute?:                          #ExitRoute
			GetExitRoutesRequest?:               #GetExitRoutesRequest
			GetExitRoutesResponse?:              #GetExitRoutesResponse
			GetMobileTunnelConfigRequest?:       #GetMobileTunnelConfigRequest
			MobileTunnelConfig?:                 #MobileTunnelConfig
			GetMobileTunnelConfigResponse?:      #GetMobileTunnelConfigResponse
			GetRuntimeStateRequest?:             #GetRuntimeStateRequest
			GetRuntimeStateResponse?:            #GetRuntimeStateResponse
			WatchChangesRequest?:                #WatchChangesRequest
			WatchChangesResponse?:               #WatchChangesResponse
			Task?:                               #Task
			TaskEvent?:                          #TaskEvent
			GetTasksRequest?:                    #GetTasksRequest
			GetTasksResponse?:                   #GetTasksResponse
			GetTaskRequest?:                     #GetTaskRequest
			GetTaskResponse?:                    #GetTaskResponse
			TaskProgressUpdate?:                 #TaskProgressUpdate
			WatchTaskRequest?:                   #WatchTaskRequest
			WatchTaskResponse?:                  #WatchTaskResponse
			RuntimeState?:                       #RuntimeState
			RuntimePeerStatus?:                  #RuntimePeerStatus
			RuntimeCompatibility?:               #RuntimeCompatibility
			SetExitRouteRequest?:                #SetExitRouteRequest
			SetExitRouteResponse?:               #SetExitRouteResponse
			ClearExitRouteRequest?:              #ClearExitRouteRequest
			ClearExitRouteResponse?:             #ClearExitRouteResponse
			CloudImage?:                         #CloudImage
			ProvisionerImage?:                   #ProvisionerImage
			Release?:                            #Release
			GetProtosdReleasesRequest?:          #GetProtosdReleasesRequest
			GetProtosdReleasesResponse?:         #GetProtosdReleasesResponse
			GetProvisionerImagesRequest?:        #GetProvisionerImagesRequest
			GetProvisionerImagesResponse?:       #GetProvisionerImagesResponse
			UploadProvisionerImageRequest?:      #UploadProvisionerImageRequest
			UploadProvisionerImageResponse?:     #UploadProvisionerImageResponse
			RemoveProvisionerImageRequest?:      #RemoveProvisionerImageRequest
			RemoveProvisionerImageResponse?:     #RemoveProvisionerImageResponse
			CoreEndpoint?:                       #CoreEndpoint
			HostAgentConnectionStatus?:          #HostAgentConnectionStatus
			SystemStatus?:                       #SystemStatus
			GetSystemStatusRequest?:             #GetSystemStatusRequest
			GetSystemStatusResponse?:            #GetSystemStatusResponse
			StartHostAgentRequest?:              #StartHostAgentRequest
			StartHostAgentResponse?:             #StartHostAgentResponse
			StopHostAgentRequest?:               #StopHostAgentRequest
			StopHostAgentResponse?:              #StopHostAgentResponse
			Commit?:                             #Commit
			CommitGraphRelation?:                #CommitGraphRelation
			CommitGraphItem?:                    #CommitGraphItem
			CommitGraph?:                        #CommitGraph
			GetLocalCommitsRequest?:             #GetLocalCommitsRequest
			GetLocalCommitsResponse?:            #GetLocalCommitsResponse
			GetRemoteCommitsRequest?:            #GetRemoteCommitsRequest
			GetRemoteCommitsResponse?:           #GetRemoteCommitsResponse
			CommitDiffValue?:                    #CommitDiffValue
			CommitDiffField?:                    #CommitDiffField
			CommitDiffRow?:                      #CommitDiffRow
			CommitDiffTable?:                    #CommitDiffTable
			CommitDiffTaskContext?:              #CommitDiffTaskContext
			CommitDiff?:                         #CommitDiff
			GetCommitDiffRequest?:               #GetCommitDiffRequest
			GetCommitDiffResponse?:              #GetCommitDiffResponse
			SqlCell?:                            #SqlCell
			SqlRow?:                             #SqlRow
			ExecuteSqlRequest?:                  #ExecuteSqlRequest
			ExecuteSqlResponse?:                 #ExecuteSqlResponse
			CreateEpochCheckpointRequest?:       #CreateEpochCheckpointRequest
			CreateEpochCheckpointResponse?:      #CreateEpochCheckpointResponse
			Space?:                              #Space
			ListSpacesRequest?:                  #ListSpacesRequest
			ListSpacesResponse?:                 #ListSpacesResponse
			CreateSpaceRequest?:                 #CreateSpaceRequest
			CreateSpaceResponse?:                #CreateSpaceResponse
			SpaceFileEntry?:                     #SpaceFileEntry
			ListSpaceFilesRequest?:              #ListSpaceFilesRequest
			ListSpaceFilesResponse?:             #ListSpaceFilesResponse
			ReadSpaceFileRequest?:               #ReadSpaceFileRequest
			ReadSpaceFileResponse?:              #ReadSpaceFileResponse
			WriteSpaceFileRequest?:              #WriteSpaceFileRequest
			WriteSpaceFileResponse?:             #WriteSpaceFileResponse
			CreateSpaceFolderRequest?:           #CreateSpaceFolderRequest
			CreateSpaceFolderResponse?:          #CreateSpaceFolderResponse
			DeleteSpaceFileRequest?:             #DeleteSpaceFileRequest
			DeleteSpaceFileResponse?:            #DeleteSpaceFileResponse
			SetFilePinPolicyRequest?:            #SetFilePinPolicyRequest
			SetFilePinPolicyResponse?:           #SetFilePinPolicyResponse
			CreateFileShareLinkRequest?:         #CreateFileShareLinkRequest
			CreateFileShareLinkResponse?:        #CreateFileShareLinkResponse
			StorageSummary?:                     #StorageSummary
			GetStorageSummaryRequest?:           #GetStorageSummaryRequest
			GetStorageSummaryResponse?:          #GetStorageSummaryResponse
			ContinuityCopy?:                     #ContinuityCopy
			ContinuitySnapshot?:                 #ContinuitySnapshot
			ContinuityStatus?:                   #ContinuityStatus
			GetContinuityStatusRequest?:         #GetContinuityStatusRequest
			GetContinuityStatusResponse?:        #GetContinuityStatusResponse
			CreateContinuitySnapshotRequest?:    #CreateContinuitySnapshotRequest
			CreateContinuitySnapshotResponse?:   #CreateContinuitySnapshotResponse
			AppCatalogItem?:                     #AppCatalogItem
			ListAppCatalogRequest?:              #ListAppCatalogRequest
			ListAppCatalogResponse?:             #ListAppCatalogResponse
			AppGrant?:                           #AppGrant
			ListAppGrantsRequest?:               #ListAppGrantsRequest
			ListAppGrantsResponse?:              #ListAppGrantsResponse
			SetAppGrantRequest?:                 #SetAppGrantRequest
			SetAppGrantResponse?:                #SetAppGrantResponse
			RevokeAppGrantRequest?:              #RevokeAppGrantRequest
			RevokeAppGrantResponse?:             #RevokeAppGrantResponse
			Persona?:                            #Persona
			ListPersonasRequest?:                #ListPersonasRequest
			ListPersonasResponse?:               #ListPersonasResponse
			CreatePersonaRequest?:               #CreatePersonaRequest
			CreatePersonaResponse?:              #CreatePersonaResponse
			UpdatePersonaAutonomyRequest?:       #UpdatePersonaAutonomyRequest
			UpdatePersonaAutonomyResponse?:      #UpdatePersonaAutonomyResponse
			ChatThread?:                         #ChatThread
			ChatTraceEntry?:                     #ChatTraceEntry
			ChatMessage?:                        #ChatMessage
			ListChatThreadsRequest?:             #ListChatThreadsRequest
			ListChatThreadsResponse?:            #ListChatThreadsResponse
			CreateChatThreadRequest?:            #CreateChatThreadRequest
			CreateChatThreadResponse?:           #CreateChatThreadResponse
			ListChatMessagesRequest?:            #ListChatMessagesRequest
			ListChatMessagesResponse?:           #ListChatMessagesResponse
			SendChatMessageRequest?:             #SendChatMessageRequest
			SendChatMessageResponse?:            #SendChatMessageResponse
			ResolveChatApprovalRequest?:         #ResolveChatApprovalRequest
			ResolveChatApprovalResponse?:        #ResolveChatApprovalResponse
			SetInstanceOSVersionRequest?:        #SetInstanceOSVersionRequest
			SetInstanceOSVersionResponse?:       #SetInstanceOSVersionResponse
			PublishOSReleaseRequest?:            #PublishOSReleaseRequest
			PublishOSReleaseResponse?:           #PublishOSReleaseResponse
		}
	}]
	lenses: []
}

migration: contract.migration
proto:     contract.proto
