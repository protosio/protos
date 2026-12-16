package hostinitv1

#HostStatusRequest: {}

#HostStatusResponse: {
	active_slot?:      string
	inactive_slot?:    string
	os_version?:       string
	verity_root_hash?: string
	boot_committed?:   bool
	boot_tries_left?:  int32
	boot_tries_done?:  int32
	boot_entry_name?:  string
	uptime_seconds?:   uint64
	tpm2_available?:   bool
	kvm_available?:    bool
	state_encrypted?:  bool
	state_filesystem?: string
	services?: [...#ServiceState]
}

#ServiceState: {
	name?:           string
	pid?:            int32
	status?:         string
	restarts?:       uint32
	last_exit_code?: int32
	last_error?:     string
}

#StageOSUpdateHeader: {
	version?:                string
	target_slot?:            string
	rootfs_total_bytes?:     uint64
	verity_root_hash?:       string
	verity_data_blocks?:     uint64
	verity_data_block_size?: uint32
	verity_hash_block_size?: uint32
	verity_salt?:            string
	boot_tries?:             uint32
	uki_total_bytes?:        uint64
	signature?:              bytes
}

#CopySlotRange: {
	src_offset?: uint64
	dst_offset?: uint64
	length?:     uint64
}

#SlotDataChunk: {
	offset?: uint64
	data?:   bytes
}

#StageOSUpdateChunk: {
	header?:           #StageOSUpdateHeader
	slot_data?:        #SlotDataChunk
	copy_from_active?: #CopySlotRange
	uki_data?:         bytes
}

#StageOSUpdateResponse: {
	target_slot?:        string
	staged_entry_name?:  string
	verity_root_hash?:   string
	bytes_written?:      uint64
	bytes_copied_local?: uint64
	message?:            string
}

#CommitBootRequest: {
	reason?: string
}

#CommitBootResponse: {
	committed?:       bool
	boot_entry_name?: string
	active_slot?:     string
	message?:         string
}

#RebootRequest: {
	mode?:   string
	reason?: string
}

#RebootResponse: {
	accepted?: bool
	message?:  string
}

#DiagnosticsRequest: {
	source?:    string
	max_bytes?: uint64
	follow?:    bool
}

#DiagnosticsChunk: {
	source?: string
	data?:   bytes
}

#RestartServiceRequest: {
	name?: string
}

#RestartServiceResponse: {
	restarted?: bool
	message?:   string
}

contract: {
	surface: "hostinit-grpc"
	migration: {
		id:                  "protos-hostinit-v0.0"
		lineage_id:          "protos.hostinit"
		from_version:        ""
		to_version:          "0.0"
		compatibility:       "full"
		backward_compatible: true
		forward_compatible:  true
	}
	proto: {
		syntax:     "proto3"
		package:    "hostinit"
		go_package: "github.com/protosio/protos/internal/hostinit/proto;proto"
		services: [{
			name: "HostInit"
			rpcs: [
				{name: "HostStatus", request: "HostStatusRequest", response: "HostStatusResponse"},
				{name: "StageOSUpdate", request: "StageOSUpdateChunk", request_stream: true, response: "StageOSUpdateResponse"},
				{name: "CommitBoot", request: "CommitBootRequest", response: "CommitBootResponse"},
				{name: "Reboot", request: "RebootRequest", response: "RebootResponse"},
				{name: "StreamDiagnostics", request: "DiagnosticsRequest", response: "DiagnosticsChunk", response_stream: true},
				{name: "RestartService", request: "RestartServiceRequest", response: "RestartServiceResponse"},
			]
		}]
		declarations: [
			{kind: "message", name: "HostStatusRequest", fields: []},
			{kind: "message", name: "HostStatusResponse", fields: [
				{type: "string", name: "active_slot", number: 1},
				{type: "string", name: "inactive_slot", number: 2},
				{type: "string", name: "os_version", number: 3},
				{type: "string", name: "verity_root_hash", number: 4},
				{type: "bool", name: "boot_committed", number: 5},
				{type: "int32", name: "boot_tries_left", number: 6},
				{type: "int32", name: "boot_tries_done", number: 7},
				{type: "string", name: "boot_entry_name", number: 8},
				{type: "uint64", name: "uptime_seconds", number: 9},
				{type: "bool", name: "tpm2_available", number: 10},
				{type: "bool", name: "kvm_available", number: 11},
				{type: "bool", name: "state_encrypted", number: 12},
				{type: "string", name: "state_filesystem", number: 13},
				{rule: "repeated", type: "ServiceState", name: "services", number: 14},
			]},
			{kind: "message", name: "ServiceState", fields: [
				{type: "string", name: "name", number: 1},
				{type: "int32", name: "pid", number: 2},
				{type: "string", name: "status", number: 3},
				{type: "uint32", name: "restarts", number: 4},
				{type: "int32", name: "last_exit_code", number: 5},
				{type: "string", name: "last_error", number: 6},
			]},
			{kind: "message", name: "StageOSUpdateHeader", fields: [
				{type: "string", name: "version", number: 1},
				{type: "string", name: "target_slot", number: 2},
				{type: "uint64", name: "rootfs_total_bytes", number: 3},
				{type: "string", name: "verity_root_hash", number: 4},
				{type: "uint64", name: "verity_data_blocks", number: 5},
				{type: "uint32", name: "verity_data_block_size", number: 6},
				{type: "uint32", name: "verity_hash_block_size", number: 7},
				{type: "string", name: "verity_salt", number: 8},
				{type: "uint32", name: "boot_tries", number: 9},
				{type: "uint64", name: "uki_total_bytes", number: 10},
				{type: "bytes", name: "signature", number: 11},
			]},
			{kind: "message", name: "CopySlotRange", fields: [
				{type: "uint64", name: "src_offset", number: 1},
				{type: "uint64", name: "dst_offset", number: 2},
				{type: "uint64", name: "length", number: 3},
			]},
			{kind: "message", name: "SlotDataChunk", fields: [
				{type: "uint64", name: "offset", number: 1},
				{type: "bytes", name: "data", number: 2},
			]},
			{kind: "message", name: "StageOSUpdateChunk", oneofs: [{
				name: "payload"
				fields: [
					{type: "StageOSUpdateHeader", name: "header", number: 1},
					{type: "SlotDataChunk", name: "slot_data", number: 2},
					{type: "CopySlotRange", name: "copy_from_active", number: 3},
					{type: "bytes", name: "uki_data", number: 4},
				]
			}]},
			{kind: "message", name: "StageOSUpdateResponse", fields: [
				{type: "string", name: "target_slot", number: 1},
				{type: "string", name: "staged_entry_name", number: 2},
				{type: "string", name: "verity_root_hash", number: 3},
				{type: "uint64", name: "bytes_written", number: 4},
				{type: "uint64", name: "bytes_copied_local", number: 5},
				{type: "string", name: "message", number: 6},
			]},
			{kind: "message", name: "CommitBootRequest", fields: [
				{type: "string", name: "reason", number: 1},
			]},
			{kind: "message", name: "CommitBootResponse", fields: [
				{type: "bool", name: "committed", number: 1},
				{type: "string", name: "boot_entry_name", number: 2},
				{type: "string", name: "active_slot", number: 3},
				{type: "string", name: "message", number: 4},
			]},
			{kind: "message", name: "RebootRequest", fields: [
				{type: "string", name: "mode", number: 1},
				{type: "string", name: "reason", number: 2},
			]},
			{kind: "message", name: "RebootResponse", fields: [
				{type: "bool", name: "accepted", number: 1},
				{type: "string", name: "message", number: 2},
			]},
			{kind: "message", name: "DiagnosticsRequest", fields: [
				{type: "string", name: "source", number: 1},
				{type: "uint64", name: "max_bytes", number: 2},
				{type: "bool", name: "follow", number: 3},
			]},
			{kind: "message", name: "DiagnosticsChunk", fields: [
				{type: "string", name: "source", number: 1},
				{type: "bytes", name: "data", number: 2},
			]},
			{kind: "message", name: "RestartServiceRequest", fields: [
				{type: "string", name: "name", number: 1},
			]},
			{kind: "message", name: "RestartServiceResponse", fields: [
				{type: "bool", name: "restarted", number: 1},
				{type: "string", name: "message", number: 2},
			]},
		]
	}
}

lineage: {
	name: "protos.hostinit"
	schemas: [{
		version: [0, 0]
		schema: {
			HostStatusRequest?:      #HostStatusRequest
			HostStatusResponse?:     #HostStatusResponse
			ServiceState?:           #ServiceState
			StageOSUpdateHeader?:    #StageOSUpdateHeader
			CopySlotRange?:          #CopySlotRange
			SlotDataChunk?:          #SlotDataChunk
			StageOSUpdateChunk?:     #StageOSUpdateChunk
			StageOSUpdateResponse?:  #StageOSUpdateResponse
			CommitBootRequest?:      #CommitBootRequest
			CommitBootResponse?:     #CommitBootResponse
			RebootRequest?:          #RebootRequest
			RebootResponse?:         #RebootResponse
			DiagnosticsRequest?:     #DiagnosticsRequest
			DiagnosticsChunk?:       #DiagnosticsChunk
			RestartServiceRequest?:  #RestartServiceRequest
			RestartServiceResponse?: #RestartServiceResponse
		}
	}]
	lenses: []
}

migration: contract.migration
proto:     contract.proto
