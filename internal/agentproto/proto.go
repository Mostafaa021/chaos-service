// Package agentproto is the wire format between the chaos server and its
// agents (request-flows §5.14). Every call goes from the agent to the server,
// as JSON over HTTP with the environment's bearer token.
//
//	POST /agent/register                 Register  → Settings
//	POST /agent/claim                    Claim     → 200 Assignment | 204 nothing to do
//	POST /agent/runs/{id}/heartbeat      Heartbeat → HeartbeatReply
//	POST /agent/runs/{id}/record         Record    → 204
//	POST /agent/runs/{id}/events         Events    → 204
//	POST /agent/runs/{id}/report         Report    → 204
//
// Every call about a run carries the fencing token of its lease. 409 means the
// token is old: another agent owns the run, and nothing was written.
package agentproto

import (
	"encoding/json"

	"github.com/Mostafaa021/chaos-service/internal/rollback"
	"github.com/Mostafaa021/chaos-service/internal/storage"
)

type Register struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Cluster string `json:"cluster,omitempty"` // where it runs; only if Settings.Cluster asks for it
}

// Settings are the timings the server dictates, so both sides agree on them.
type Settings struct {
	Environment string `json:"environment"`
	RenewMs     int64  `json:"renewMs"`     // heartbeat this often
	SelfAbortMs int64  `json:"selfAbortMs"` // no answer for this long: stop and roll back
	// Cluster is the one this environment belongs to. Until the agent has shown
	// that it runs there, it gets no work and doesn't count as connected.
	Cluster string `json:"cluster,omitempty"`
}

type Claim struct {
	Name    string          `json:"name"`
	Kind    storage.JobKind `json:"kind"`
	Cluster string          `json:"cluster,omitempty"` // as in Register
}

type Assignment struct {
	RunID          string          `json:"runId"`
	Token          int64           `json:"token"`
	Kind           storage.JobKind `json:"kind"`
	Name           string          `json:"name"`
	Fault          string          `json:"fault"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
	Seed           int64           `json:"seed"`
	Version        string          `json:"version"` // of the saved experiment, for the report
	Experiment     json.RawMessage `json:"experiment"`
	NextSeq        int64           `json:"nextSeq"` // number of the next event
	// MaxTargets is the most targets at once in this environment, for a new run.
	// The agent never goes past its own config.
	MaxTargets int `json:"maxTargets,omitempty"`

	// Recover: the previous agent is gone. Roll back what Record (nil if the
	// run never saved one) says, sweep by run ID, never inject.
	Recover bool             `json:"recover"`
	Record  *rollback.Record `json:"record,omitempty"`
}

type Heartbeat struct {
	Token int64 `json:"token"`
}

type HeartbeatReply struct {
	Abort  bool   `json:"abort"`
	Reason string `json:"reason,omitempty"`
}

type Record struct {
	Token  int64            `json:"token"`
	Record *rollback.Record `json:"record"`
}

type Events struct {
	Token  int64                 `json:"token"`
	Events []storage.StoredEvent `json:"events"`
}

type Report struct {
	Token    int64           `json:"token"`
	Status   string          `json:"status"`
	Reason   string          `json:"reason"`
	ExitCode int             `json:"exitCode"`
	Report   json.RawMessage `json:"report,omitempty"`
}
