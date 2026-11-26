package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	pbApic "github.com/protosio/protos/apic/proto"
	"google.golang.org/protobuf/proto"
)

// Text and label helpers ported from the Flutter client (text_helpers.dart,
// join_modes.dart and the helpers at the end of protos_app.dart).

func nonEmpty(value string) string { return strings.TrimSpace(value) }

// orText returns the first non-blank value.
func orText(values ...string) string {
	for _, value := range values {
		if v := strings.TrimSpace(value); v != "" {
			return v
		}
	}
	return ""
}

func fallbackText(value string) string { return orText(value, "n/a") }

func shortHash(value string, length int) string {
	value = strings.TrimSpace(value)
	if len(value) <= length {
		return value
	}
	return value[:length]
}

func shortPeerID(id string) string { return orText(shortHash(id, 10), "n/a") }
func shortTaskID(id string) string { return shortHash(id, 8) }

func capitalize(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

var listSeparator = regexp.MustCompile(`[\n,]`)

// credentialPairs parses "KEY=value" pairs separated by commas or newlines.
func credentialPairs(text string) map[string]string {
	pairs := map[string]string{}
	for _, raw := range listSeparator.Split(text, -1) {
		key, value, ok := strings.Cut(raw, "=")
		if !ok {
			continue
		}
		if key = strings.TrimSpace(key); key != "" {
			pairs[key] = strings.TrimSpace(value)
		}
	}
	return pairs
}

// routeCIDRs splits a comma- or newline-separated CIDR list.
func routeCIDRs(text string) []string {
	var cidrs []string
	for _, raw := range listSeparator.Split(text, -1) {
		if v := strings.TrimSpace(raw); v != "" {
			cidrs = append(cidrs, v)
		}
	}
	return cidrs
}

const (
	joinModeAny       = "any"
	joinModeNewUser   = "new_user"
	joinModeNewDevice = "new_device"
)

func normalizeJoinMode(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer("-", "_", " ", "_").Replace(value)
	switch value {
	case "", joinModeAny:
		return value
	case "user", "newuser", joinModeNewUser:
		return joinModeNewUser
	case "device", "newdevice", joinModeNewDevice:
		return joinModeNewDevice
	}
	return value
}

func joinModeMatches(inviteMode, requestedMode string) bool {
	invite, requested := normalizeJoinMode(inviteMode), normalizeJoinMode(requestedMode)
	return invite == "" || invite == joinModeAny || requested == "" || requested == joinModeAny || invite == requested
}

func joinModeLabel(value string) string {
	switch normalizeJoinMode(value) {
	case joinModeNewUser:
		return "New user"
	case joinModeNewDevice:
		return "New device"
	case joinModeAny, "":
		return "Any"
	}
	return value
}

func inviteMode(invite *pbApic.StartDeviceInviteResponse) string {
	return orText(normalizeJoinMode(invite.GetJoinMode()), joinModeNewDevice)
}

func inviteActiveText(invite *pbApic.StartDeviceInviteResponse) string {
	mode := joinModeLabel(inviteMode(invite))
	if code := nonEmpty(invite.GetVerificationCode()); code != "" {
		return mode + " invite code " + code
	}
	return mode + " invite active"
}

func nearbyRowID(org *pbApic.NearbyOrganisation) string {
	return orText(org.GetChannel(), "mdns") + "/" + orText(org.GetOrganisationId(), "unknown") + "/" +
		orText(org.GetPeerId(), "peer") + "/" + orText(org.GetInviteId(), "invite")
}

func taskTitle(task *pbApic.Task) string {
	return orText(task.GetTitle(), task.GetStream(), task.GetId())
}

func taskStatusValue(status string) string { return orText(capitalize(status), "n/a") }

func taskSubjectLabel(task *pbApic.Task) string {
	kind, id := nonEmpty(task.GetSubjectType()), nonEmpty(task.GetSubjectId())
	switch {
	case kind == "":
		return id
	case id == "":
		return kind
	}
	return kind + " " + id
}

func taskAttemptsLabel(task *pbApic.Task) string {
	if task.GetMaxAttempts() <= 0 {
		return strconv.Itoa(int(task.GetAttempts()))
	}
	return fmt.Sprintf("%d/%d", task.GetAttempts(), task.GetMaxAttempts())
}

func progressLabel(progress int32) string { return fmt.Sprintf("%d%%", progress) }

func progressValue(progress int32) float32 {
	return float32(min(max(progress, 0), 100)) / 100
}

func localMinute(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func taskDateLabel(value string) string {
	value = nonEmpty(value)
	if value == "" {
		return "n/a"
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return localMinute(parsed)
		}
	}
	return value
}

func unixLabel(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	return localMinute(time.Unix(seconds, 0))
}

func imageDateLabel(image *pbApic.ProvisionerImage) string {
	if label := unixLabel(image.GetUpdatedAtUnix()); label != "" {
		return label
	}
	return orText(image.GetDateSuffix(), "n/a")
}

func imageAgeLabel(image *pbApic.ProvisionerImage) string {
	seconds := image.GetUpdatedAtUnix()
	if seconds <= 0 {
		return "n/a"
	}
	age := time.Since(time.Unix(seconds, 0))
	switch {
	case age < 0:
		return "0h"
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(age.Hours()/24))
	case age >= time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return "<1h"
}

func prettyJSON(value string) string {
	value = nonEmpty(value)
	if value == "" {
		return "n/a"
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(value), "", "  "); err != nil {
		return value
	}
	return out.String()
}

func jsonInt(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil
	}
	return 0, false
}

func byteCount(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	value := float64(n)
	for _, suffix := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f%s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1fPiB", value/unit)
}

func taskDetailsSummary(value string) string {
	value = nonEmpty(value)
	if value == "" || value == "{}" {
		return ""
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(value), &values); err != nil {
		return value
	}
	var parts []string
	if uploaded, ok := jsonInt(values["bytes_uploaded"]); ok {
		if total, ok := jsonInt(values["archive_size_bytes"]); ok && total > 0 {
			parts = append(parts, byteCount(uploaded)+" / "+byteCount(total))
		} else {
			parts = append(parts, byteCount(uploaded))
		}
	}
	if percent, ok := jsonInt(values["percent"]); ok && percent >= 0 && percent <= 100 {
		parts = append(parts, fmt.Sprintf("%d%%", percent))
	}
	for _, key := range []string{"image_id", "image_ref", "target_digest", "platform", "instance"} {
		if v, ok := values[key]; ok {
			if text := nonEmpty(fmt.Sprint(v)); text != "" {
				parts = append(parts, key+"="+text)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "  ")
	}
	compact, _ := json.Marshal(values)
	return string(compact)
}

func instanceReplicationText(instance *pbApic.CloudInstance) string {
	if nonEmpty(instance.GetPeerId()) == "" {
		return "not applicable"
	}
	if instance.GetReplicationRouted() {
		return "routed"
	}
	return "not routed"
}

func endpointKind(value string) string {
	switch value {
	case "api-socket":
		return "API socket"
	case "embedded-api":
		return "Embedded API"
	case "p2p-port":
		return "P2P port"
	case "p2p-listen":
		return "P2P listen"
	}
	return value
}

func deployFieldsByName(options *pbApic.GetInstanceDeployOptionsResponse) map[string]*pbApic.InstanceDeployField {
	fields := map[string]*pbApic.InstanceDeployField{}
	for _, field := range options.GetFields() {
		fields[field.GetName()] = field
	}
	return fields
}

func hasOptions(field *pbApic.InstanceDeployField) bool { return len(field.GetOptions()) > 0 }

func fieldHasValue(field *pbApic.InstanceDeployField, value string) bool {
	for _, option := range field.GetOptions() {
		if option.GetValue() == value {
			return true
		}
	}
	return false
}

// preferredFieldValue keeps a still-offered choice, then the core's default,
// then the first option.
func preferredFieldValue(field *pbApic.InstanceDeployField, current string) string {
	if !hasOptions(field) {
		return ""
	}
	if fieldHasValue(field, current) {
		return current
	}
	if v := nonEmpty(field.GetValue()); v != "" && fieldHasValue(field, v) {
		return v
	}
	return field.GetOptions()[0].GetValue()
}

func selectedOption(field *pbApic.InstanceDeployField, value string) *pbApic.InstanceDeployFieldOption {
	for _, option := range field.GetOptions() {
		if option.GetValue() == value {
			return option
		}
	}
	return nil
}

func optionDisplay(option *pbApic.InstanceDeployFieldOption) string {
	if option == nil {
		return "n/a"
	}
	label := orText(option.GetLabel(), option.GetValue())
	if description := nonEmpty(option.GetDescription()); description != "" {
		return label + " - " + description
	}
	return label
}

func routeOutput(route *pbApic.ExitRoute) string {
	lines := []string{fmt.Sprintf("Routing local traffic through %s (%s)", route.GetInstanceName(), route.GetPublicIp())}
	if len(route.GetCidrs()) > 0 {
		lines = append(lines, "Routed CIDRs: "+strings.Join(route.GetCidrs(), ", "))
	}
	if dns := nonEmpty(route.GetDnsServer()); dns != "" {
		lines = append(lines, "Forwarding external DNS through "+dns)
	}
	return strings.Join(lines, "\n")
}

func isSelfPeer(peer *pbApic.RuntimePeerStatus, local string) bool {
	local = nonEmpty(local)
	return local != "" && peer.GetPeerId() == local
}

func peerLabel(peer *pbApic.RuntimePeerStatus, local string) string {
	label := shortHash(peer.GetPeerId(), 12)
	if isSelfPeer(peer, local) {
		return label + " (self)"
	}
	return label
}

func peerRouting(peer *pbApic.RuntimePeerStatus) string {
	if peer.GetRouted() {
		return "Routed"
	}
	return "Not routed"
}

func peerRoles(peer *pbApic.RuntimePeerStatus, local string) string {
	var roles []string
	if isSelfPeer(peer, local) {
		roles = append(roles, "self")
	}
	if peer.GetStateProvider() {
		roles = append(roles, "provider")
	}
	if peer.GetRelayOnly() {
		roles = append(roles, "relay-only")
	}
	if peer.GetIgnored() {
		roles = append(roles, "ignored")
	}
	if len(roles) == 0 {
		return "peer"
	}
	return strings.Join(roles, ", ")
}

func peerCompatibility(peer *pbApic.RuntimePeerStatus) string {
	switch {
	case peer.GetIncompatible():
		return "Incompatible"
	case peer.GetCompatible():
		return "Compatible"
	}
	return "Unknown"
}

func peerReason(peer *pbApic.RuntimePeerStatus) string {
	if reason := nonEmpty(peer.GetReason()); reason != "" {
		return reason
	}
	var errs []string
	for _, value := range peer.GetLastDialErrors() {
		if nonEmpty(value) != "" {
			errs = append(errs, value)
		}
	}
	sort.Strings(errs)
	if len(errs) == 0 {
		return "n/a"
	}
	return errs[0]
}

func commitStateLabel(commit *pbApic.Commit) string {
	if len(commit.GetStates()) == 0 {
		return "unknown"
	}
	states := make([]string, 0, len(commit.GetStates()))
	for _, state := range commit.GetStates() {
		states = append(states, capitalize(state))
	}
	return strings.Join(states, ", ")
}

func commitParentLabel(commit *pbApic.Commit) string {
	var parents []string
	for _, hash := range commit.GetParentHashes() {
		if nonEmpty(hash) != "" {
			parents = append(parents, shortHash(hash, 12))
		}
	}
	return strings.Join(parents, ", ")
}

func commitDiffRowCount(diff *pbApic.CommitDiff) int {
	count := 0
	for _, table := range diff.GetTables() {
		count += len(table.GetRows())
	}
	return count
}

func commitDiffOperationSummary(table *pbApic.CommitDiffTable) string {
	counts := map[string]int{}
	var order []string
	for _, row := range table.GetRows() {
		op := orText(row.GetChangeType(), "changed")
		if counts[op] == 0 {
			order = append(order, op)
		}
		counts[op]++
	}
	if len(order) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(order))
	for _, op := range order {
		parts = append(parts, fmt.Sprintf("%s %d", op, counts[op]))
	}
	return strings.Join(parts, ", ")
}

func sqlCellLabel(row *pbApic.SqlRow, column int) string {
	cells := row.GetCells()
	if column < 0 || column >= len(cells) {
		return ""
	}
	if cells[column].GetIsNull() {
		return "NULL"
	}
	return cells[column].GetValue()
}

func tsvValue(value string) string {
	normalized := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(value)
	if !strings.ContainsAny(normalized, "\t\n\"") {
		return normalized
	}
	return `"` + strings.ReplaceAll(normalized, `"`, `""`) + `"`
}

func sqlResultTSV(result *pbApic.ExecuteSqlResponse) string {
	if result == nil {
		return ""
	}
	if len(result.GetColumns()) == 0 {
		return orText(result.GetMessage(), fmt.Sprintf("%d rows affected", result.GetRowsAffected()))
	}
	header := make([]string, len(result.GetColumns()))
	for i, column := range result.GetColumns() {
		header[i] = tsvValue(column)
	}
	lines := []string{strings.Join(header, "\t")}
	for _, row := range result.GetRows() {
		cells := make([]string, len(result.GetColumns()))
		for i := range cells {
			cells[i] = tsvValue(sqlCellLabel(row, i))
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	if result.GetTruncated() {
		lines = append(lines, "# truncated")
	}
	return strings.Join(lines, "\n")
}

func cloneTask(task *pbApic.Task) *pbApic.Task { return proto.Clone(task).(*pbApic.Task) }

func itoa[T ~int32 | ~int64 | ~uint64 | ~int](n T) string { return strconv.FormatInt(int64(n), 10) }

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}
