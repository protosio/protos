module github.com/protosio/protos/network/modules/ipc

go 1.27.3

toolchain go1.27.4

require (
	github.com/protosio/protos v0.0.0
	google.golang.org/grpc v1.83.2
)

require (
	golang.org/x/net v0.61.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260526163538-3dc84a4a5aaa // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/protosio/protos => ../../..
