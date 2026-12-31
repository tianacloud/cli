// Package quota provides user-facing explanations for space quota refusals.
package quota

import (
	"net/http"
	"strings"

	"github.com/tianacloud/cli/internal/clientconfig"
)

const (
	Exceeded       = "QUOTA_EXCEEDED"
	TenantExceeded = "TENANT_QUOTA_EXCEEDED"
	UsageURL       = clientconfig.DefaultManagementOrigin + "/console/usage"
	Action         = "请前往 Tiana 官网查看用量 " + UsageURL
	Check          = "空间配额受限，请确认算力是否已耗尽或存储是否超限。"
)

func IsRejection(status int, code string) bool {
	return status == http.StatusForbidden && (code == Exceeded || code == TenantExceeded)
}

func Message(reason string) string {
	switch strings.ToLower(reason) {
	case "compute":
		return "当前空间算力已耗尽，补充算力或等待额度刷新后即可继续使用。"
	case "compute_and_storage":
		return "当前空间算力已耗尽，存储也已超限。请释放存储，并补充算力或等待额度刷新。"
	case "storage":
		return "当前空间存储已超限，请先释放存储。"
	default:
		return Check
	}
}

type Rejection struct {
	Code, Message, RequestID string
	Cause                    error
}

func (e *Rejection) Error() string { return e.Code + ": " + e.Message + Action }
func (e *Rejection) Unwrap() error { return e.Cause }
