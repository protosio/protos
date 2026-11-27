package apic

import (
	"context"
	"errors"
	"strings"

	pbApic "github.com/protosio/protos/apic/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// errorDetailUnaryInterceptor attaches an ErrorDetail to every failed call so
// every client can show the same short title and hint without parsing
// diagnostic text. It keeps the status code, message and any existing
// details.
func errorDetailUnaryInterceptor(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
	resp, err := handler(ctx, req)
	if err == nil {
		return resp, nil
	}
	return resp, withErrorDetail(err)
}

func withErrorDetail(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		st = status.New(codeOf(err), err.Error())
	}
	for _, d := range st.Details() {
		if _, has := d.(*pbApic.ErrorDetail); has {
			return st.Err()
		}
	}
	withDetail, detailErr := st.WithDetails(describeError(st.Code(), st.Message()))
	if detailErr != nil {
		log.Errorf("attach error detail: %v", detailErr)
		return st.Err()
	}
	return withDetail.Err()
}

func codeOf(err error) codes.Code {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return codes.Canceled
	}
	return codes.Unknown
}

// errorKind is one family of failures people can do something about.
type errorKind struct {
	code    string
	title   string
	hint    string
	grpc    []codes.Code
	phrases []string
}

// errorKinds are checked in order; the first that matches wins.
var errorKinds = []errorKind{
	{
		code: "unresolved_write", title: "Change still being confirmed",
		hint:    "Your change was accepted but not yet confirmed by another machine. Wait a moment instead of retrying.",
		phrases: []string{"write outcome unresolved"},
	},
	{
		code: "not_initialized", title: "Protos isn't set up yet",
		hint:    "Create or join an organisation first.",
		phrases: []string{"must be initialized", "not initialized", "not been initialized"},
	},
	{
		// The core's own words say what is unsupported and what to use instead.
		code: "unsupported", title: "Not supported",
		phrases: []string{"unsupported"},
	},
	{
		code: "not_supported", title: "Not available on this device",
		hint:    "This device can't do that. Use a device or machine that has the capability.",
		grpc:    []codes.Code{codes.Unimplemented},
		phrases: []string{"capability", "not supported", "not available on this", "does not run the mesh"},
	},
	{
		code: "provider_auth", title: "The provider rejected the credentials",
		hint:    "Check the provider's API token or keys in Providers.",
		grpc:    []codes.Code{codes.Unauthenticated, codes.PermissionDenied},
		phrases: []string{"unauthorized", "unauthenticated", "invalid token", "invalid credentials", "forbidden", "status 401", "status 403", "(401)", "(403)"},
	},
	{
		code: "quota", title: "The provider refused the request",
		hint:    "The account may be out of quota or that machine size is unavailable here. Try another size or location.",
		grpc:    []codes.Code{codes.ResourceExhausted},
		phrases: []string{"quota", "limit exceeded", "resource_limit", "insufficient", "out of stock", "unavailable in"},
	},
	{
		code: "already_exists", title: "That name is taken",
		hint:    "Pick a different name.",
		grpc:    []codes.Code{codes.AlreadyExists},
		phrases: []string{"already exists", "duplicate", "unique constraint"},
	},
	{
		code: "not_found", title: "It no longer exists",
		hint:    "It may have been removed on another device. Refresh and try again.",
		grpc:    []codes.Code{codes.NotFound},
		phrases: []string{"no rows in result set", "not found", "does not exist", "no such"},
	},
	{
		code: "unreachable", title: "Couldn't reach the machine",
		hint:    "Check the machine is running and the mesh network is on, then try again.",
		grpc:    []codes.Code{codes.Unavailable, codes.DeadlineExceeded},
		phrases: []string{"connection refused", "no route to host", "deadline exceeded", "timed out", "timeout", "unreachable", "failed to dial", "connection reset", "no peer", "failed to find peer", "network is down"},
	},
	{
		// The core's own words say exactly which value is wrong.
		code: "invalid_input", title: "Something in the form isn't right",
		grpc:    []codes.Code{codes.InvalidArgument, codes.OutOfRange},
		phrases: []string{"invalid", "cannot be empty", "is required", "must be"},
	},
	{
		code: "failed_precondition", title: "Not possible right now",
		hint:    "Something it depends on isn't ready yet. Try again shortly.",
		grpc:    []codes.Code{codes.FailedPrecondition, codes.Aborted},
	},
	{
		code: "cancelled", title: "Cancelled",
		hint: "The request was cancelled before it finished.",
		grpc: []codes.Code{codes.Canceled},
	},
}

// describeError turns a failure into a stable code, a short title and a hint.
// Phrases win over gRPC codes because many core errors travel as Unknown.
func describeError(code codes.Code, message string) *pbApic.ErrorDetail {
	lower := strings.ToLower(message)
	for _, kind := range errorKinds {
		for _, phrase := range kind.phrases {
			if strings.Contains(lower, phrase) {
				return detailOf(kind, message)
			}
		}
	}
	for _, kind := range errorKinds {
		for _, c := range kind.grpc {
			if c == code {
				return detailOf(kind, message)
			}
		}
	}
	return detailOf(errorKind{code: "internal", title: "Something went wrong"}, message)
}

// detailOf uses the diagnostic message as the hint when a kind has no fixed
// advice.
func detailOf(kind errorKind, message string) *pbApic.ErrorDetail {
	hint := kind.hint
	if hint == "" {
		hint = sentence(message)
	}
	return &pbApic.ErrorDetail{Code: kind.code, Title: kind.title, Hint: hint}
}

func sentence(message string) string {
	message = strings.TrimSpace(message)
	if message == "" {
		return ""
	}
	message = strings.ToUpper(message[:1]) + message[1:]
	if !strings.HasSuffix(message, ".") {
		message += "."
	}
	return message
}
