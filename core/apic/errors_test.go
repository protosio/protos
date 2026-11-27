package apic

import (
	"context"
	"fmt"
	"testing"

	pbApic "github.com/protosio/protos/apic/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestDescribeError(t *testing.T) {
	cases := []struct {
		code    codes.Code
		message string
		want    string
	}{
		{codes.Unknown, "failed to select one: sql: no rows in result set", "not_found"},
		{codes.FailedPrecondition, "Protos must be initialized before inviting a device", "not_initialized"},
		{codes.Unknown, "cannot deploy instance: this protosd instance does not have the provisioner capability", "not_supported"},
		{codes.Unknown, "hcloud: unauthorized (401)", "provider_auth"},
		{codes.Unknown, "server type unavailable in fsn1: resource_limit_exceeded", "quota"},
		{codes.Unknown, "dial tcp 10.0.0.1:443: connection refused", "unreachable"},
		{codes.Unavailable, "transport is closing", "unreachable"},
		{codes.Unknown, "invalid web port 70000: must be between 1 and 65535", "invalid_input"},
		{codes.FailedPrecondition, "write outcome unresolved; observe the exact receipt before retrying", "unresolved_write"},
		{codes.FailedPrecondition, "local peer identity is not available", "failed_precondition"},
		{codes.Unknown, "failed to execute SQL: unsupported SQL: SHOW", "unsupported"},
		{codes.Unknown, "kaboom", "internal"},
	}
	for _, c := range cases {
		got := describeError(c.code, c.message)
		if got.GetCode() != c.want || got.GetTitle() == "" || got.GetHint() == "" {
			t.Errorf("describeError(%v, %q) = %+v, want code %q with a title and hint", c.code, c.message, got, c.want)
		}
	}
	if hint := describeError(codes.Unknown, "invalid web port 0").GetHint(); hint != "Invalid web port 0." {
		t.Errorf("invalid_input hint = %q, want the core's words as a sentence", hint)
	}
}

func TestWithErrorDetailKeepsStatusAndExistingDetails(t *testing.T) {
	err := withErrorDetail(fmt.Errorf("wrap: %w", context.DeadlineExceeded))
	st, _ := status.FromError(err)
	if st.Code() != codes.DeadlineExceeded {
		t.Fatalf("code = %v, want DeadlineExceeded", st.Code())
	}
	detail := errorDetailOf(t, st)
	if detail.GetCode() != "unreachable" {
		t.Fatalf("detail code = %q, want unreachable", detail.GetCode())
	}

	receipt, _ := status.New(codes.FailedPrecondition, "write outcome unresolved; observe the exact receipt before retrying").
		WithDetails(&pbApic.WriteConfirmation{EventId: "event-1"})
	st, _ = status.FromError(withErrorDetail(receipt.Err()))
	if len(st.Details()) != 2 {
		t.Fatalf("details = %d, want the receipt and the error detail", len(st.Details()))
	}
	if again, _ := status.FromError(withErrorDetail(st.Err())); len(again.Details()) != 2 {
		t.Fatalf("withErrorDetail added a second ErrorDetail")
	}
}

func errorDetailOf(t *testing.T, st *status.Status) *pbApic.ErrorDetail {
	t.Helper()
	for _, d := range st.Details() {
		if detail, ok := d.(*pbApic.ErrorDetail); ok {
			return detail
		}
	}
	t.Fatalf("no ErrorDetail on %v", st)
	return nil
}
