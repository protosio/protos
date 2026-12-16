package protos

#Machine: {
	id:                   string
	name:                 string
	kind:                 string
	desired_status?:      string
	replication_priority: int
	desired_os_version?:  string
	os_release_url?:      string
}

#CloudMachineMetadata: {
	id:                      string
	cloud_id:                string
	provider_resource_id?:   string
	public_ip:               string
	location:                string
	architecture:            string
	public_key:              string
	lifecycle_owner_peer_id: string
}

#CloudProvider: {
	id:   string
	name: string
	type: string
	auth: _
}

#App: {
	id:                     string
	name:                   string
	installer_ref:          string
	instance_id:            string
	desired_status:         string
	persistence:            bool
	public_key:             string
	web_port:               int
	space_id:               string
	app_mode:               string
	catalog_id:             string
	manifest_cue?:          string
	encrypted_key_envelope?: string
}

#Organisation: {
	id:         string
	name:       string
	created_at: string
}

#Space: {
	id:                string
	name:              string
	kind:              string
	color:             string
	swarmfs_scope:     string
	swarmfs_namespace: string
	description?:      string
	created_at:        string
}

#Persona: {
	id:              string
	space_id:        string
	name:            string
	role:            string
	description?:    string
	system_prompt?:  string
	host_machine_id: string
	autonomy_tier:   string
	public_key:      string
	status:          string
	created_at:      string
}

#ChatThread: {
	id:         string
	space_id:   string
	title:      string
	kind:       string
	persona_id: string
	pinned:     bool
	updated_at: string
	created_at: string
}

#ChatMessage: {
	id:                   string
	thread_id:            string
	space_id:             string
	author_kind:          string
	author_id:            string
	author_name:          string
	author_device:        string
	summary:              string
	plan_json?:           string
	trace_json?:          string
	approval_status:      string
	approval_title:       string
	approval_action_json?: string
	write_event_id:       string
	replicated_peers:     int
	created_at:           string
}

#AppGrant: {
	id:           string
	app_id:       string
	space_id:     string
	subject_kind: string
	subject_id:   string
	capability:   string
	granted_by:   string
	created_at:   string
}

#ContinuitySnapshot: {
	id:          string
	space_id:    string
	target_kind: string
	label:       string
	commit_hash: string
	root_hash:   string
	swarmfs_ref: string
	size_bytes:  int
	verified_at: string
	status:      string
	created_at:  string
}

#User: {
	id:          string
	username:    string
	name?:       string
	is_disabled: bool
}

#UserDeviceMetadata: {
	id:                   string
	public_key:           string
	user_id:              string
	name:                 string
	replication_priority: int
}

#Peer: {
	id:         string
	public_key: string
}

#Task: {
	id:            string
	task_stream:   string
	subject_type:  string
	subject_id:    string
	status:        string
	title:         string
	message:       string
	progress:      int
	payload:       _
	result?:       _
	error_message?: string
	attempts:      int
	max_attempts:  int
	created_at:    string
	updated_at:    string
	started_at?:   string
	finished_at?:  string
}

#TaskEvent: {
	id:         string
	task_id:    string
	status:     string
	message:    string
	progress:   int
	details?:   _
	created_at: string
}

// TaskOperationFact is immutable, append-only recovery authority for a task
// operation. Its identity and payload are deterministic application data: it
// deliberately has no observer timestamp, executor, attempt, or mutable
// progress fields, so two peers recording the same fact produce identical
// content.
#TaskOperationFact: {
	id:             string
	task_id:        string
	fact_kind:      string
	operation_key:  string
	intent_digest:  string
	author_peer_id: string
	subject_type:   string
	subject_id:     string
	payload:        _
}

#ExitRoute: {
	id:             string
	device_id:      string
	instance_id:    string
	desired_status: string
	dns_server:     string
	cidrs:          string
}

contract: {
	surface: "sql"
	// The Swarmion Cedar genesis schema of the Protos Meta OS database.
	// Phase-1 schema profile (no secondary indexes) allows Cedar policy
	// enforcement and certified epoch cuts directly inside Swarmion.
	genesis: {
		id:      "protos-db-genesis-v2"
		profile: "cedar-v1"
	}
	schema: {
		tables: [
			{
				name: "machines"
				go: name: "MACHINE"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "kind", type: "VARCHAR(255)", not_null: true, go: {name: "KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "desired_status", type: "VARCHAR(255)", go: {name: "DESIRED_STATUS", sq_type: "StringField"}},
					{name: "replication_priority", type: "INT", not_null: true, go: {name: "REPLICATION_PRIORITY", sq_type: "NumberField", ddl: "notnull"}},
					{name: "desired_os_version", type: "VARCHAR(128)", not_null: true, default: "''", go: {name: "DESIRED_OS_VERSION", sq_type: "StringField", ddl: "notnull"}},
					{name: "os_release_url", type: "VARCHAR(512)", not_null: true, default: "''", go: {name: "OS_RELEASE_URL", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "cloud_machines_metadata"
				go: name: "CLOUD_MACHINE_METADATA"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "cloud_id", type: "VARCHAR(255)", not_null: true, go: {name: "CLOUD_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "provider_resource_id", type: "VARCHAR(255)", go: {name: "PROVIDER_RESOURCE_ID", sq_type: "StringField"}},
					{name: "public_ip", type: "VARCHAR(255)", not_null: true, go: {name: "PUBLIC_IP", sq_type: "StringField", ddl: "notnull"}},
					{name: "location", type: "VARCHAR(255)", not_null: true, go: {name: "LOCATION", sq_type: "StringField", ddl: "notnull"}},
					{name: "architecture", type: "VARCHAR(255)", not_null: true, go: {name: "ARCHITECTURE", sq_type: "StringField", ddl: "notnull"}},
					{name: "public_key", type: "VARCHAR(255)", not_null: true, go: {name: "PUBLIC_KEY", sq_type: "StringField", ddl: "notnull"}},
					{name: "lifecycle_owner_peer_id", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "LIFECYCLE_OWNER_PEER_ID", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "cloud_providers"
				go: name: "CLOUD_PROVIDER"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "type", type: "VARCHAR(255)", not_null: true, go: {name: "TYPE", sq_type: "StringField", ddl: "notnull"}},
					{name: "auth", type: "JSON", not_null: true, go: {name: "AUTH", sq_type: "JSONField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "apps"
				go: name: "APP"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "installer_ref", type: "VARCHAR(255)", not_null: true, go: {name: "INSTALLER_REF", sq_type: "StringField", ddl: "notnull"}},
					{name: "instance_id", type: "VARCHAR(255)", not_null: true, go: {name: "INSTANCE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "desired_status", type: "VARCHAR(255)", not_null: true, go: {name: "DESIRED_STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "persistence", type: "TINYINT(1)", not_null: true, go: {name: "PERSISTENCE", sq_type: "BooleanField", ddl: "notnull"}},
					{name: "public_key", type: "VARCHAR(255)", not_null: true, go: {name: "PUBLIC_KEY", sq_type: "StringField", ddl: "notnull"}},
					{name: "web_port", type: "INT", not_null: true, go: {name: "WEB_PORT", sq_type: "NumberField", ddl: "notnull"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, default: "''", go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "app_mode", type: "VARCHAR(32)", not_null: true, default: "'always_on'", go: {name: "APP_MODE", sq_type: "StringField", ddl: "notnull"}},
					{name: "catalog_id", type: "VARCHAR(128)", not_null: true, default: "''", go: {name: "CATALOG_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "manifest_cue", type: "TEXT", go: {name: "MANIFEST_CUE", sq_type: "StringField"}},
					{name: "encrypted_key_envelope", type: "TEXT", go: {name: "ENCRYPTED_KEY_ENVELOPE", sq_type: "StringField"}},
				]
				indexes: []
			},
			{
				name: "organisations"
				go: name: "ORGANISATION"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "spaces"
				go: name: "SPACE"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "kind", type: "VARCHAR(32)", not_null: true, default: "'personal'", go: {name: "KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "color", type: "VARCHAR(32)", not_null: true, default: "'emerald'", go: {name: "COLOR", sq_type: "StringField", ddl: "notnull"}},
					{name: "swarmfs_scope", type: "VARCHAR(32)", not_null: true, default: "'private'", go: {name: "SWARMFS_SCOPE", sq_type: "StringField", ddl: "notnull"}},
					{name: "swarmfs_namespace", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "SWARMFS_NAMESPACE", sq_type: "StringField", ddl: "notnull"}},
					{name: "description", type: "TEXT", go: {name: "DESCRIPTION", sq_type: "StringField"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "personas"
				go: name: "PERSONA"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "role", type: "VARCHAR(128)", not_null: true, go: {name: "ROLE", sq_type: "StringField", ddl: "notnull"}},
					{name: "description", type: "TEXT", go: {name: "DESCRIPTION", sq_type: "StringField"}},
					{name: "system_prompt", type: "TEXT", go: {name: "SYSTEM_PROMPT", sq_type: "StringField"}},
					{name: "host_machine_id", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "HOST_MACHINE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "autonomy_tier", type: "VARCHAR(32)", not_null: true, default: "'ask_first'", go: {name: "AUTONOMY_TIER", sq_type: "StringField", ddl: "notnull"}},
					{name: "public_key", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "PUBLIC_KEY", sq_type: "StringField", ddl: "notnull"}},
					{name: "status", type: "VARCHAR(32)", not_null: true, default: "'ready'", go: {name: "STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "chat_threads"
				go: name: "CHAT_THREAD"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "title", type: "VARCHAR(255)", not_null: true, go: {name: "TITLE", sq_type: "StringField", ddl: "notnull"}},
					{name: "kind", type: "VARCHAR(32)", not_null: true, default: "'personal_agent'", go: {name: "KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "persona_id", type: "VARCHAR(36)", not_null: true, default: "''", go: {name: "PERSONA_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "pinned", type: "TINYINT(1)", not_null: true, default: "0", go: {name: "PINNED", sq_type: "BooleanField", ddl: "notnull"}},
					{name: "updated_at", type: "VARCHAR(64)", not_null: true, go: {name: "UPDATED_AT", sq_type: "StringField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "chat_messages"
				go: name: "CHAT_MESSAGE"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "thread_id", type: "VARCHAR(36)", not_null: true, go: {name: "THREAD_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "author_kind", type: "VARCHAR(32)", not_null: true, go: {name: "AUTHOR_KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "author_id", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "AUTHOR_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "author_name", type: "VARCHAR(255)", not_null: true, go: {name: "AUTHOR_NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "author_device", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "AUTHOR_DEVICE", sq_type: "StringField", ddl: "notnull"}},
					{name: "summary", type: "TEXT", not_null: true, go: {name: "SUMMARY", sq_type: "StringField", ddl: "notnull"}},
					{name: "plan_json", type: "TEXT", go: {name: "PLAN_JSON", sq_type: "StringField"}},
					{name: "trace_json", type: "TEXT", go: {name: "TRACE_JSON", sq_type: "StringField"}},
					{name: "approval_status", type: "VARCHAR(32)", not_null: true, default: "'none'", go: {name: "APPROVAL_STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "approval_title", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "APPROVAL_TITLE", sq_type: "StringField", ddl: "notnull"}},
					{name: "approval_action_json", type: "TEXT", go: {name: "APPROVAL_ACTION_JSON", sq_type: "StringField"}},
					{name: "write_event_id", type: "VARCHAR(128)", not_null: true, default: "''", go: {name: "WRITE_EVENT_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "replicated_peers", type: "INT", not_null: true, default: "0", go: {name: "REPLICATED_PEERS", sq_type: "NumberField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "app_grants"
				go: name: "APP_GRANT"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "app_id", type: "VARCHAR(36)", not_null: true, go: {name: "APP_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, default: "''", go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_kind", type: "VARCHAR(32)", not_null: true, go: {name: "SUBJECT_KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_id", type: "VARCHAR(255)", not_null: true, go: {name: "SUBJECT_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "capability", type: "VARCHAR(128)", not_null: true, go: {name: "CAPABILITY", sq_type: "StringField", ddl: "notnull"}},
					{name: "granted_by", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "GRANTED_BY", sq_type: "StringField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "continuity_snapshots"
				go: name: "CONTINUITY_SNAPSHOT"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "space_id", type: "VARCHAR(36)", not_null: true, default: "''", go: {name: "SPACE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "target_kind", type: "VARCHAR(32)", not_null: true, go: {name: "TARGET_KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "label", type: "VARCHAR(255)", not_null: true, go: {name: "LABEL", sq_type: "StringField", ddl: "notnull"}},
					{name: "commit_hash", type: "VARCHAR(64)", not_null: true, default: "''", go: {name: "COMMIT_HASH", sq_type: "StringField", ddl: "notnull"}},
					{name: "root_hash", type: "VARCHAR(64)", not_null: true, default: "''", go: {name: "ROOT_HASH", sq_type: "StringField", ddl: "notnull"}},
					{name: "swarmfs_ref", type: "VARCHAR(255)", not_null: true, default: "''", go: {name: "SWARMFS_REF", sq_type: "StringField", ddl: "notnull"}},
					{name: "size_bytes", type: "BIGINT", not_null: true, default: "0", go: {name: "SIZE_BYTES", sq_type: "NumberField", ddl: "notnull"}},
					{name: "verified_at", type: "VARCHAR(64)", not_null: true, default: "''", go: {name: "VERIFIED_AT", sq_type: "StringField", ddl: "notnull"}},
					{name: "status", type: "VARCHAR(32)", not_null: true, default: "'verified'", go: {name: "STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "users"
				go: name: "USER"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "username", type: "VARCHAR(255)", not_null: true, go: {name: "USERNAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "name", type: "VARCHAR(255)", go: {name: "NAME", sq_type: "StringField"}},
					{name: "is_disabled", type: "TINYINT(1)", not_null: true, go: {name: "IS_DISABLED", sq_type: "BooleanField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "user_devices_metadata"
				go: name: "USER_DEVICE_METADATA"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "public_key", type: "VARCHAR(255)", not_null: true, go: {name: "PUBLIC_KEY", sq_type: "StringField", ddl: "notnull"}},
					{name: "user_id", type: "VARCHAR(36)", not_null: true, go: {name: "USER_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "name", type: "VARCHAR(255)", not_null: true, go: {name: "NAME", sq_type: "StringField", ddl: "notnull"}},
					{name: "replication_priority", type: "INT", not_null: true, go: {name: "REPLICATION_PRIORITY", sq_type: "NumberField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "peers"
				go: name: "PEER"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "public_key", type: "VARCHAR(255)", not_null: true, go: {name: "PUBLIC_KEY", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "tasks"
				go: name: "TASK"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "task_stream", type: "VARCHAR(255)", not_null: true, go: {name: "TASK_STREAM", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_type", type: "VARCHAR(255)", not_null: true, go: {name: "SUBJECT_TYPE", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_id", type: "VARCHAR(255)", not_null: true, go: {name: "SUBJECT_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "owner_peer_id", type: "VARCHAR(255)", not_null: true, go: {name: "OWNER_PEER_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "status", type: "VARCHAR(64)", not_null: true, go: {name: "STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "title", type: "VARCHAR(255)", not_null: true, go: {name: "TITLE", sq_type: "StringField", ddl: "notnull"}},
					{name: "message", type: "TEXT", not_null: true, go: {name: "MESSAGE", sq_type: "StringField", ddl: "notnull"}},
					{name: "progress", type: "INT", not_null: true, go: {name: "PROGRESS", sq_type: "NumberField", ddl: "notnull"}},
					{name: "payload", type: "JSON", not_null: true, go: {name: "PAYLOAD", sq_type: "JSONField", ddl: "notnull"}},
					{name: "result", type: "JSON", go: {name: "RESULT", sq_type: "JSONField"}},
					{name: "error_message", type: "TEXT", go: {name: "ERROR_MESSAGE", sq_type: "StringField"}},
					{name: "attempts", type: "INT", not_null: true, go: {name: "ATTEMPTS", sq_type: "NumberField", ddl: "notnull"}},
					{name: "max_attempts", type: "INT", not_null: true, go: {name: "MAX_ATTEMPTS", sq_type: "NumberField", ddl: "notnull"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
					{name: "updated_at", type: "VARCHAR(64)", not_null: true, go: {name: "UPDATED_AT", sq_type: "StringField", ddl: "notnull"}},
					{name: "started_at", type: "VARCHAR(64)", go: {name: "STARTED_AT", sq_type: "StringField"}},
					{name: "finished_at", type: "VARCHAR(64)", go: {name: "FINISHED_AT", sq_type: "StringField"}},
				]
				indexes: []
			},
			{
				name: "task_events"
				go: name: "TASK_EVENT"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "task_id", type: "VARCHAR(36)", not_null: true, go: {name: "TASK_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "status", type: "VARCHAR(64)", not_null: true, go: {name: "STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "message", type: "TEXT", not_null: true, go: {name: "MESSAGE", sq_type: "StringField", ddl: "notnull"}},
					{name: "progress", type: "INT", not_null: true, go: {name: "PROGRESS", sq_type: "NumberField", ddl: "notnull"}},
					{name: "details", type: "JSON", go: {name: "DETAILS", sq_type: "JSONField"}},
					{name: "created_at", type: "VARCHAR(64)", not_null: true, go: {name: "CREATED_AT", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "task_operation_facts"
				go: name: "TASK_OPERATION_FACT"
				columns: [
					{name: "id", type: "VARCHAR(64)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "task_id", type: "VARCHAR(36)", not_null: true, go: {name: "TASK_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "fact_kind", type: "VARCHAR(128)", not_null: true, go: {name: "FACT_KIND", sq_type: "StringField", ddl: "notnull"}},
					{name: "operation_key", type: "VARCHAR(255)", not_null: true, go: {name: "OPERATION_KEY", sq_type: "StringField", ddl: "notnull"}},
					{name: "intent_digest", type: "VARCHAR(64)", not_null: true, go: {name: "INTENT_DIGEST", sq_type: "StringField", ddl: "notnull"}},
					{name: "author_peer_id", type: "VARCHAR(255)", not_null: true, go: {name: "AUTHOR_PEER_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_type", type: "VARCHAR(128)", not_null: true, go: {name: "SUBJECT_TYPE", sq_type: "StringField", ddl: "notnull"}},
					{name: "subject_id", type: "VARCHAR(255)", not_null: true, go: {name: "SUBJECT_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "payload", type: "JSON", not_null: true, go: {name: "PAYLOAD", sq_type: "JSONField", ddl: "notnull"}},
				]
				indexes: []
			},
			{
				name: "exit_routes"
				go: name: "EXIT_ROUTE"
				columns: [
					{name: "id", type: "VARCHAR(36)", primary_key: true, not_null: true, go: {name: "ID", sq_type: "StringField", ddl: "notnull primarykey"}},
					{name: "device_id", type: "VARCHAR(36)", not_null: true, go: {name: "DEVICE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "instance_id", type: "VARCHAR(36)", not_null: true, go: {name: "INSTANCE_ID", sq_type: "StringField", ddl: "notnull"}},
					{name: "desired_status", type: "VARCHAR(255)", not_null: true, go: {name: "DESIRED_STATUS", sq_type: "StringField", ddl: "notnull"}},
					{name: "dns_server", type: "VARCHAR(255)", not_null: true, go: {name: "DNS_SERVER", sq_type: "StringField", ddl: "notnull"}},
					{name: "cidrs", type: "TEXT", not_null: true, go: {name: "CIDRS", sq_type: "StringField", ddl: "notnull"}},
				]
				indexes: []
			},
		]
	}
	go: package: "protosv01"
}

migration: contract.migration
schema:    contract.schema
go:        contract.go
