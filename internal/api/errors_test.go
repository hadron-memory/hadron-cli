package api

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func gqlErr(code string) error {
	return gqlerror.List{{Message: "boom", Extensions: map[string]any{"code": code}}}
}

func TestHasErrorCodeReadsNon200GraphQLEnvelope(t *testing.T) {
	refusal := gqlerror.List{{Message: "stale", Extensions: map[string]any{"code": "NODE_WRITE_CONFLICT"}}}
	err := &graphql.HTTPError{StatusCode: 409, Response: graphql.Response{Errors: refusal}}
	if !HasErrorCode(err, "NODE_WRITE_CONFLICT") {
		t.Error("a typed conflict in a non-200 response must take the proposal-preserving branch")
	}
	if HasErrorCode(err, "NODE_NOT_FOUND") {
		t.Error("a different error code must not match")
	}
}

func TestIsGraphQLValidationForReadsHTTPErrorEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name, message, code string
		want                bool
	}{
		{"model field", `Cannot query field "model" on type "TeamWorkItem".`, "GRAPHQL_VALIDATION_FAILED", true},
		{"model argument", `Unknown argument "model" on field "recordTeamWork".`, "GRAPHQL_VALIDATION_FAILED", true},
		{"another field", `Cannot query field "other" on type "TeamWorkItem".`, "GRAPHQL_VALIDATION_FAILED", false},
		{"business error", `Cannot query field "model" on type "TeamWorkItem".`, "FORBIDDEN", false},
		{"unrelated refusal", `model was refused`, "FORBIDDEN", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &graphql.HTTPError{StatusCode: 400, Response: graphql.Response{Errors: gqlerror.List{{Message: tc.message, Extensions: map[string]any{"code": tc.code}}}}}
			if got := IsGraphQLValidationFor(err, "model"); got != tc.want {
				t.Errorf("model validation = %v, want %v: %s", got, tc.want, err)
			}
		})
	}
}

func TestMapBulkTemplateCap1701(t *testing.T) {
	if got := exitcode.FromError(MapError(gqlErr("BULK_TARGETS_TOO_MANY"))); got != exitcode.Usage {
		t.Fatalf("exit=%d", got)
	}
}

func TestMapError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"CHAT_TURN_BUSY 3671", gqlErr("CHAT_TURN_BUSY"), exitcode.Conflict},
		// cli#3681 (hadron-server teamReadBudget, retryable: true): a team read
		// that found the server busy answered, but nothing was wrong with the
		// request: 7, so a caller retries later rather than treating it as a
		// generic failure (1).
		{"TEAM_READ_BUSY 3681", gqlErr("TEAM_READ_BUSY"), exitcode.Unavailable},

		// cli#2738: a protected secret STAGES a change for a passkey; too many open
		// requests on one secret. The secret's state: 5, never the default 1.
		{"SECRET_PROTECTED_NEEDS_PASSKEY 2738", gqlErr("SECRET_PROTECTED_NEEDS_PASSKEY"), exitcode.Conflict},
		{"SECRET_CHANGE_REQUEST_LIMIT 2738", gqlErr("SECRET_CHANGE_REQUEST_LIMIT"), exitcode.Conflict},

		// cli#1846: the manager grant verbs. A person who does not manage the App
		// (or an unknown App or grant: one answer) and a withdrawal by someone who
		// is not the recorded requester are permission refusals: 8.
		{"GRANT_NOT_MANAGER 1846", gqlErr("GRANT_NOT_MANAGER"), exitcode.Forbidden},
		{"GRANT_NOT_REQUESTER 1846", gqlErr("GRANT_NOT_REQUESTER"), exitcode.Forbidden},

		// cli#3197: a refused grant selection list is the caller's input: 2.
		{"SELECTION_EMPTY 3197", gqlErr("SELECTION_EMPTY"), exitcode.Usage},
		{"SELECTION_TOO_LARGE 3197", gqlErr("SELECTION_TOO_LARGE"), exitcode.Usage},
		{"SELECTION_DUPLICATE_GRANT 3197", gqlErr("SELECTION_DUPLICATE_GRANT"), exitcode.Usage},
		{"SELECTION_MIXED_APPS 3197", gqlErr("SELECTION_MIXED_APPS"), exitcode.Usage},

		// #2308: a worker without a signed schedule.create grant.
		{"trigger grant required 2308", gqlErr("TRIGGER_GRANT_REQUIRED"), exitcode.Forbidden},

		// cli#3050: restartWorkerSession's refusals (cor:agt:070:08 S4a). The
		// grant door is the authority class — and must beat the _REQUIRED
		// suffix rule, which would call it a usage error. The target's state
		// refusals are conflicts; the gone target rides _NOT_FOUND below.
		{"restart grant required 3050", gqlErr("RESTART_GRANT_REQUIRED"), exitcode.Forbidden},
		{"restart no open session 3050", gqlErr("NO_OPEN_SESSION"), exitcode.Conflict},
		{"restart no live host 3050", gqlErr("NO_LIVE_HOST"), exitcode.Conflict},
		{"restart team paused 3050", gqlErr("TEAM_PAUSED"), exitcode.Conflict},
		{"restart worker stopped 3050", gqlErr("WORKER_STOPPED"), exitcode.Conflict},
		{"restart worker not found 3050", gqlErr("WORKER_NOT_FOUND"), exitcode.NotFound},
		{"restart app not found 3050", gqlErr("APP_NOT_FOUND"), exitcode.NotFound},

		// cli#3200: a strict collection's undeclared field is the caller's
		// input to fix (server#5196).
		{"field not declared 3200", gqlErr("FIELD_NOT_DECLARED"), exitcode.Usage},

		// #1706 content-validation report refusals.
		{"validation reporter_unknown", gqlErr("CONTENT_VALIDATION_REPORTER_UNKNOWN"), exitcode.Forbidden},
		{"validation reporter_is_author", gqlErr("CONTENT_VALIDATION_REPORTER_IS_AUTHOR"), exitcode.Forbidden},
		{"validation node_revision_invalid", gqlErr("CONTENT_VALIDATION_NODE_REVISION_INVALID"), exitcode.Usage},
		{"validation task_revision_invalid", gqlErr("CONTENT_VALIDATION_TASK_REVISION_INVALID"), exitcode.Usage},
		{"validation wrong_task", gqlErr("CONTENT_VALIDATION_WRONG_TASK"), exitcode.Usage},
		{"validation not_configured", gqlErr("CONTENT_VALIDATION_NOT_CONFIGURED"), exitcode.Conflict},
		{"validation task_broken", gqlErr("CONTENT_VALIDATION_TASK_BROKEN"), exitcode.Conflict},
		{"validation run_id_conflict", gqlErr("CONTENT_VALIDATION_RUN_ID_CONFLICT"), exitcode.Conflict},

		// cli#1776: the owner no longer qualifies for an organization Agent
		// (hadron-server#3626): authenticated but not permitted, the class of
		// AGENT_SUBSCRIPTION_REQUIRED; exit 8 ruled at the gate, not the default 1.
		{"BOOT_PROMPT_INSTALL_LICENSE_INACTIVE", gqlErr("BOOT_PROMPT_INSTALL_LICENSE_INACTIVE"), exitcode.Forbidden},

		// cli#1868: the worker grant request refusals (hadron-server createGrant,
		// requestGrantSignature). No GRANT_* case existed, so all exited 1.
		{"GRANT_REQUESTER_NOT_WORKER", gqlErr("GRANT_REQUESTER_NOT_WORKER"), exitcode.Forbidden},
		{"GRANT_HOLDER_NOT_ALLOWED", gqlErr("GRANT_HOLDER_NOT_ALLOWED"), exitcode.Forbidden},
		{"SECRET_AUTO_DELETE_NOT_ALLOWED", gqlErr("SECRET_AUTO_DELETE_NOT_ALLOWED"), exitcode.Forbidden},
		{"SECRET_AUTO_DELETE_NEEDS_LIMIT", gqlErr("SECRET_AUTO_DELETE_NEEDS_LIMIT"), exitcode.Usage},
		{"GRANT_ACTION_UNKNOWN", gqlErr("GRANT_ACTION_UNKNOWN"), exitcode.Usage},
		{"GRANT_VALUES_INVALID", gqlErr("GRANT_VALUES_INVALID"), exitcode.Usage},
		{"GRANT_TERMS_INVALID", gqlErr("GRANT_TERMS_INVALID"), exitcode.Usage},
		{"TASK_ROLE_NOT_RUNNABLE", gqlErr("TASK_ROLE_NOT_RUNNABLE"), exitcode.Usage},
		{"GRANT_NOT_PENDING", gqlErr("GRANT_NOT_PENDING"), exitcode.Conflict},
		{"GRANT_EXPIRED", gqlErr("GRANT_EXPIRED"), exitcode.Conflict},
		{"GRANT_TERMS_UNREPRESENTABLE", gqlErr("GRANT_TERMS_UNREPRESENTABLE"), exitcode.Conflict},

		{"nil", nil, exitcode.OK},
		// cli#1335: the decision group's refusals (hadron-server #1641).
		{"QUESTION_FORBIDDEN", gqlErr("QUESTION_FORBIDDEN"), exitcode.Forbidden},
		{"QUESTION_NOT_DECIDER", gqlErr("QUESTION_NOT_DECIDER"), exitcode.Forbidden},
		{"QUESTION_NOT_ASKER", gqlErr("QUESTION_NOT_ASKER"), exitcode.Forbidden},
		{"QUESTION_IMPERSONATION_REFUSED", gqlErr("QUESTION_IMPERSONATION_REFUSED"), exitcode.Forbidden},
		{"QUESTION_INVALID", gqlErr("QUESTION_INVALID"), exitcode.Usage},
		{"QUESTION_TIER_TOO_LOW", gqlErr("QUESTION_TIER_TOO_LOW"), exitcode.Usage},
		{"QUESTION_DECIDER_NOT_ELIGIBLE", gqlErr("QUESTION_DECIDER_NOT_ELIGIBLE"), exitcode.Usage},
		{"QUESTION_RECOMMENDATION_MISSING", gqlErr("QUESTION_RECOMMENDATION_MISSING"), exitcode.Usage},
		{"QUESTION_UNKNOWN_OPTION", gqlErr("QUESTION_UNKNOWN_OPTION"), exitcode.Usage},
		{"QUESTION_ASSIGNEE_NOT_DECIDER", gqlErr("QUESTION_ASSIGNEE_NOT_DECIDER"), exitcode.Usage},
		{"QUESTION_LOG_ENCRYPTED", gqlErr("QUESTION_LOG_ENCRYPTED"), exitcode.Usage},
		{"QUESTION_LOG_MIRRORED", gqlErr("QUESTION_LOG_MIRRORED"), exitcode.Usage},
		{"QUESTION_LOG_SYSTEM_MEMORY", gqlErr("QUESTION_LOG_SYSTEM_MEMORY"), exitcode.Usage},
		{"QUESTION_LOG_ANONYMOUS_MEMORY", gqlErr("QUESTION_LOG_ANONYMOUS_MEMORY"), exitcode.Usage},
		{"QUESTION_LOG_TOO_LARGE_FOR_FILTER", gqlErr("QUESTION_LOG_TOO_LARGE_FOR_FILTER"), exitcode.Usage},
		{"QUESTION_LOG_EXISTS", gqlErr("QUESTION_LOG_EXISTS"), exitcode.Conflict},
		{"QUESTION_ANSWER_IMMUTABLE", gqlErr("QUESTION_ANSWER_IMMUTABLE"), exitcode.Conflict},
		{"QUESTION_WITHDRAWN", gqlErr("QUESTION_WITHDRAWN"), exitcode.Conflict},
		{"QUESTION_NOT_ANSWERED", gqlErr("QUESTION_NOT_ANSWERED"), exitcode.Conflict},
		{"QUESTION_ANSWERED", gqlErr("QUESTION_ANSWERED"), exitcode.Conflict},
		{"QUESTION_NOT_FOUND", gqlErr("QUESTION_NOT_FOUND"), exitcode.NotFound},
		{"QUESTION_LOG_NOT_FOUND", gqlErr("QUESTION_LOG_NOT_FOUND"), exitcode.NotFound},
		{"template limit", gqlErr("TICKER_TEMPLATE_LIMIT_REACHED"), exitcode.Conflict},
		{"template revision", gqlErr("TICKER_TEMPLATE_REVISION_MISMATCH"), exitcode.Conflict},
		{"install target changed", gqlErr("INSTALL_TARGET_CHANGED"), exitcode.Conflict},
		{"cross-memory edges", gqlErr("CROSS_MEMORY_EDGES"), exitcode.Usage},
		{"edge loc conflict", gqlErr("EDGE_LOC_CONFLICT"), exitcode.Conflict},
		// server#5142/#5110, reached by the schema refresh #3324: an Agent with no
		// system memory at all — its state refuses, like its REVISION_* siblings: 5.
		{"AGENT_HAS_NO_SYSTEM_MEMORY 5142", gqlErr("AGENT_HAS_NO_SYSTEM_MEMORY"), exitcode.Conflict},
		{"BOOT_PROMPT_COMPILE_NOT_PERMITTED", gqlErr("BOOT_PROMPT_COMPILE_NOT_PERMITTED"), exitcode.Forbidden},
		{"BOOT_PROMPT_GRANT_REQUIRED", gqlErr("BOOT_PROMPT_GRANT_REQUIRED"), exitcode.Forbidden},
		{"BOOT_PROMPT_TARGET_RETIRED", gqlErr("BOOT_PROMPT_TARGET_RETIRED"), exitcode.Conflict},
		{"BOOT_PROMPT_NO_SOURCE", gqlErr("BOOT_PROMPT_NO_SOURCE"), exitcode.Conflict},
		{"BOOT_PROMPT_SOURCE_INVALID", gqlErr("BOOT_PROMPT_SOURCE_INVALID"), exitcode.Conflict},
		{"BOOT_PROMPT_INCLUDE_RETIRED", gqlErr("BOOT_PROMPT_INCLUDE_RETIRED"), exitcode.Conflict},
		{"BOOT_PROMPT_INCLUDE_REVISION_UNAVAILABLE", gqlErr("BOOT_PROMPT_INCLUDE_REVISION_UNAVAILABLE"), exitcode.Conflict},
		{"BOOT_PROMPT_INCLUDE_UNAVAILABLE", gqlErr("BOOT_PROMPT_INCLUDE_UNAVAILABLE"), exitcode.NotFound},
		{"BOOT_PROMPT_INCLUDE_CYCLE", gqlErr("BOOT_PROMPT_INCLUDE_CYCLE"), exitcode.Usage},
		{"BOOT_PROMPT_INCLUDE_TOO_DEEP", gqlErr("BOOT_PROMPT_INCLUDE_TOO_DEEP"), exitcode.Usage},
		{"BOOT_PROMPT_INCLUDE_SOURCE_DISALLOWED", gqlErr("BOOT_PROMPT_INCLUDE_SOURCE_DISALLOWED"), exitcode.Usage},
		{"BOOT_PROMPT_INCLUDE_MALFORMED", gqlErr("BOOT_PROMPT_INCLUDE_MALFORMED"), exitcode.Usage},
		{"BOOT_PROMPT_COMPILE_LIMIT_EXCEEDED", gqlErr("BOOT_PROMPT_COMPILE_LIMIT_EXCEEDED"), exitcode.Usage},
		// createAppMemory (cli#1176): each refusal's exit is decided, not left to
		// the default. USER_OWNED_APP_UNSUPPORTED stays on Error (1): it is a
		// platform limit pending a ruling, so no input or state change helps.
		{"app memory forbidden", gqlErr("FORBIDDEN"), exitcode.Forbidden},
		{"app memory bad input", gqlErr("BAD_USER_INPUT"), exitcode.Usage},
		// cli#2189 (rows as Jake drafted them on jake/2189-link-defect).
		{"defect link is forbidden", gqlErr("DEFECT_LINK_FORBIDDEN"), exitcode.Forbidden},
		{"defect link task lacks PR reference", gqlErr("PR_REFERENCE_MISSING"), exitcode.Conflict},
		{"defect introduction head was not frozen", gqlErr("DEFECT_HEAD_NOT_FROZEN"), exitcode.Conflict},
		{"app memory agent not installed", gqlErr("AGENT_NOT_INSTALLED"), exitcode.Usage},
		{"app memory user-owned app", gqlErr("USER_OWNED_APP_UNSUPPORTED"), exitcode.Error},
		// Manual runs in an App with several installed Agents (cli#1268,
		// hadron-server#2849): the caller fixes it by naming one with --agent.
		{"run agent required", gqlErr("RUN_AGENT_REQUIRED"), exitcode.Usage},
		{"delivery range", gqlErr("DELIVERY_SETTINGS_OUT_OF_RANGE"), exitcode.Usage},
		{"delivery relation", gqlErr("DELIVERY_SETTINGS_CONFLICT"), exitcode.Usage},
		{"ticker settings range", gqlErr("TICKER_SETTINGS_OUT_OF_RANGE"), exitcode.Usage},
		{"ticker settings conflict", gqlErr("TICKER_SETTINGS_CONFLICT"), exitcode.Conflict},
		{"short-lived ticker subscription", gqlErr("TICKER_ON_SHORT_LIVED"), exitcode.Conflict},
		{"standby unavailable", gqlErr("DELIVERY_STANDBY_UNAVAILABLE"), exitcode.Conflict},
		{"ticker consent", gqlErr("TICKER_CADENCE_NEEDS_CONSENT"), exitcode.Forbidden},
		{"ticker self subscribe", gqlErr("SUBSCRIBE_CADENCE_NEEDS_HOLDER"), exitcode.Forbidden},
		{"ticker subscribe authority", gqlErr("SUBSCRIBE_FORBIDDEN"), exitcode.Forbidden},
		{"ticker cadence", gqlErr("TICKER_CADENCE_OUT_OF_RANGE"), exitcode.Usage},
		{"ticker quiet hours", gqlErr("TICKER_QUIET_HOURS_INVALID"), exitcode.Usage},
		{"ticker name", gqlErr("TICKER_NAME_TAKEN"), exitcode.Conflict},
		{"ticker cap", gqlErr("TICKER_LIMIT_REACHED"), exitcode.Conflict},
		{"app member invalid role", gqlErr("InvalidRoleError"), exitcode.Usage},
		{"app member cap", gqlErr("MaxMembersExceededError"), exitcode.Conflict},
		{"app member orphan", gqlErr("OrphanAppError"), exitcode.Conflict},
		// Automation approval (cli#1071, hadron-server#2441): both need the adopter
		// to look again, so a state conflict. The read refusals #2434 added ride
		// FORBIDDEN, which was already mapped.
		{"automation changed", gqlErr("AUTOMATION_CHANGED"), exitcode.Conflict},
		{"automation unadopted", gqlErr("AUTOMATION_UNADOPTED"), exitcode.Conflict},
		{"reports to self", gqlErr("WORKER_REPORTS_TO_SELF"), exitcode.Usage},
		// Host poller and launch refusals (cli#831).
		{"host key required", gqlErr("HOST_KEY_REQUIRED"), exitcode.Forbidden},
		{"host scope required", gqlErr("APP_KEY_SCOPE_REQUIRED"), exitcode.Forbidden},
		{"launch grant invalid", gqlErr("LAUNCH_GRANT_INVALID"), exitcode.Forbidden},
		{"bad host registration", gqlErr("BAD_HOST_REGISTRATION"), exitcode.Usage},
		{"host call with session", gqlErr("APP_KEY_SESSION_BOUND"), exitcode.Usage},
		{"host op not collected", gqlErr("HOST_OPERATION_NOT_COLLECTED"), exitcode.Conflict},
		{"host op already reported", gqlErr("HOST_OPERATION_ALREADY_REPORTED"), exitcode.Conflict},
		{"host op not done", gqlErr("HOST_OPERATION_NOT_DONE"), exitcode.Conflict},
		{"launch refused", gqlErr("LAUNCH_REFUSED"), exitcode.Conflict},
		{"nothing to resume", gqlErr("NOTHING_TO_RESUME"), exitcode.NotFound},
		// Boot-prompt pointer refusals (cli#916 C2, hadron-server#2219 S8).
		{"boot prompt pointer not found", gqlErr("BOOT_PROMPT_POINTER_NOT_FOUND"), exitcode.NotFound},
		{"boot prompt pointer not compiled", gqlErr("BOOT_PROMPT_POINTER_NOT_COMPILED"), exitcode.Usage},
		{"boot prompt pointer wrong role", gqlErr("BOOT_PROMPT_POINTER_WRONG_ROLE"), exitcode.Usage},
		{"boot prompt pointer wrong memory", gqlErr("BOOT_PROMPT_POINTER_WRONG_MEMORY"), exitcode.Usage},
		{"boot prompt pointer session refused", gqlErr("BOOT_PROMPT_POINTER_SESSION_REFUSED"), exitcode.Forbidden},
		{"agent management worker session refused 3599", gqlErr("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED"), exitcode.Forbidden},
		// cli#1466 pin 1: the approval gate's two refusals are a credential not
		// permitted for this write, like the pointer's, so 8 (was 1 by default).
		{"boot prompt approval forbidden", gqlErr("BOOT_PROMPT_APPROVAL_FORBIDDEN"), exitcode.Forbidden},
		{"boot prompt worker session refused", gqlErr("BOOT_PROMPT_WORKER_SESSION_REFUSED"), exitcode.Forbidden},
		// A worker session managing an Agent (cor:agt:080:35, V19): not permitted for this write.
		{"agent management worker session refused", gqlErr("AGENT_MANAGEMENT_WORKER_SESSION_REFUSED"), exitcode.Forbidden},
		// Include write refusals (cli#916 C5a, hadron-server#2226 / #2165).
		{"include target unavailable", gqlErr("INCLUDE_TARGET_UNAVAILABLE"), exitcode.NotFound},
		{"include cycle", gqlErr("INCLUDE_CYCLE"), exitcode.Usage},
		{"include edge derived", gqlErr("INCLUDE_EDGE_DERIVED"), exitcode.Usage},
		{"resume refused", gqlErr("RESUME_REFUSED"), exitcode.Conflict},
		{"resume ambiguous", gqlErr("RESUME_AMBIGUOUS"), exitcode.Usage},
		{"session ended", gqlErr("SESSION_ENDED"), exitcode.Conflict},
		{"worker not held", gqlErr("WORKER_NOT_HELD"), exitcode.Conflict},
		{"worker live", gqlErr("WORKER_LIVE"), exitcode.Conflict},
		{"worker start pending", gqlErr("WORKER_START_PENDING"), exitcode.Conflict},
		// Passkey signing refusals (cli#818); the _NOT_FOUND ones ride the suffix rule.
		{"signing encrypted memory", gqlErr("ENCRYPTED_MEMORY_NOT_APPLICABLE"), exitcode.Conflict},
		{"signing request ended", gqlErr("SIGNING_REQUEST_ENDED"), exitcode.Conflict},
		{"comment not signable", gqlErr("COMMENT_NOT_SIGNABLE"), exitcode.Usage},
		{"signing not requester", gqlErr("SIGNING_REQUEST_NOT_REQUESTER"), exitcode.Forbidden},
		{"signer not found", gqlErr("SIGNER_NOT_FOUND"), exitcode.NotFound},
		{"signing request not found", gqlErr("SIGNING_REQUEST_NOT_FOUND"), exitcode.NotFound},
		{"reports to other app", gqlErr("WORKER_REPORTS_TO_OTHER_APP"), exitcode.Usage},
		{"reports to cycle", gqlErr("WORKER_REPORTS_TO_CYCLE"), exitcode.Usage},
		{"reports to retired", gqlErr("WORKER_REPORTS_TO_RETIRED"), exitcode.Conflict},
		{"reports to held", gqlErr("WORKER_REPORTS_TO_HELD"), exitcode.Conflict},
		{"reports to forbidden", gqlErr("WORKER_REPORTS_TO_FORBIDDEN"), exitcode.Forbidden},
		// #864: only whoever manages the App sets its stall schedule — a
		// permission refusal, which must not ride the _REQUIRED → Usage rule.
		{"app manager required", gqlErr("APP_MANAGER_REQUIRED"), exitcode.Forbidden},
		// #911 B1 stop signals (server #2022/#2173): setting is refused until
		// the notice lane is on (state, 5); the two scope codes name an
		// authority, so they must not ride the _REQUIRED → Usage rule.
		{"stop signal unavailable", gqlErr("STOP_SIGNAL_UNAVAILABLE"), exitcode.Conflict},
		{"stop host scope required", gqlErr("HOST_SCOPE_REQUIRED"), exitcode.Forbidden},
		{"stop signal scope forbidden", gqlErr("STOP_SIGNAL_SCOPE_FORBIDDEN"), exitcode.Forbidden},
		{"stop signal not found", gqlErr("STOP_SIGNAL_NOT_FOUND"), exitcode.NotFound},
		// #911 B2 isolation (cor:agt:080:29): setting is refused until S7b is on
		// (state, 5); the audience refusal names an authority, not an argument.
		{"worker isolation unavailable", gqlErr("WORKER_ISOLATION_UNAVAILABLE"), exitcode.Conflict},
		{"worker isolation forbidden", gqlErr("WORKER_ISOLATION_FORBIDDEN"), exitcode.Forbidden},
		{"comment deleted", gqlErr("COMMENT_DELETED"), exitcode.Conflict},
		{"comment merge folds threads", gqlErr("COMMENT_MERGE_FOLDS_THREADS"), exitcode.Usage},
		{"unauthenticated", gqlErr("UNAUTHENTICATED"), exitcode.AuthRequired},
		{"not found", gqlErr("NOT_FOUND"), exitcode.NotFound},
		{"node not found", gqlErr("NODE_NOT_FOUND"), exitcode.NotFound},
		{"approval revision mismatch", gqlErr("REVISION_MISMATCH"), exitcode.Conflict},
		{"approval placeholder", gqlErr("NODE_IS_PLACEHOLDER"), exitcode.Conflict},
		{"renumber minted node", gqlErr("NODE_MINTED"), exitcode.Conflict},
		{"encryption session expired", gqlErr("SESSION_EXPIRED"), exitcode.AuthRequired},
		{"bad input", gqlErr("BAD_USER_INPUT"), exitcode.Usage},
		{"invalid app action code", gqlErr("APP_ACTION_CODE_INVALID"), exitcode.Usage},
		// #846/hadron-server#1817: the operation-key refusals a pre-validated
		// client should never meet, but must not misclassify when it does.
		{"malformed operation key", gqlErr("BAD_UNLOCK_INPUT"), exitcode.Usage},
		{"wrong operation key", gqlErr("WRONG_KEY"), exitcode.Usage},
		{"urn not qualified", gqlErr("URN_NOT_QUALIFIED"), exitcode.Usage},    // spec 022, #540
		{"federated ref", gqlErr("FEDERATION_NOT_SUPPORTED"), exitcode.Usage}, // cor:urn:010:02, cli#3615
		{"validation", gqlErr("GRAPHQL_VALIDATION_FAILED"), exitcode.Usage},
		{"ai endpoint validation", gqlErr("AiConfigValidationError"), exitcode.Usage},
		{"unknown ai provider", gqlErr("UnknownAiProviderError"), exitcode.Usage},
		{"ai config missing", gqlErr("AiServiceConfigNotFoundError"), exitcode.NotFound},
		{"ai config name taken", gqlErr("DuplicateAiServiceConfigNameError"), exitcode.Conflict},
		{"duplicate", gqlErr("DUPLICATE_APP_AGENT"), exitcode.Conflict},
		// #1325 part b (cli#716): each fell through to the generic 1 on c9fa75a.
		{"node role rule exists", gqlErr("NODE_ROLE_RULE_EXISTS"), exitcode.Conflict},
		{"rule locked (#1334)", gqlErr("RULE_LOCKED"), exitcode.Conflict},
		{"template rule ref broken (#1334)", gqlErr("NODE_ROLE_RULE_REF_BROKEN"), exitcode.Conflict},
		{"invalid node role", gqlErr("INVALID_NODE_ROLE"), exitcode.Usage},
		{"not a task", gqlErr("NOT_A_TASK"), exitcode.Usage},
		// #1325 part c (cli#716 slice 2).
		{"template name taken", gqlErr("MEMORY_CONFIG_TEMPLATE_EXISTS"), exitcode.Conflict},
		{"spec corpus not draft", gqlErr("SPEC_CORPUS_NOT_DRAFT"), exitcode.Conflict},
		{"spec corpus mint blocked", gqlErr("SPEC_CORPUS_MINT_BLOCKED"), exitcode.Conflict},
		{"spec corpus busy", gqlErr("SPEC_CORPUS_BUSY"), exitcode.Conflict},
		{"draft bulk plan stale", gqlErr("SEARCH_REPLACE_PLAN_STALE"), exitcode.Conflict},
		{"draft bulk minted", gqlErr("SEARCH_REPLACE_NOT_DRAFT"), exitcode.Conflict},
		{"draft bulk mixed selection", gqlErr("SEARCH_REPLACE_MIXED_CORPUS"), exitcode.Conflict},
		{"draft bulk changed limit", gqlErr("SEARCH_REPLACE_MAX_NODES_CHANGED"), exitcode.Usage},
		{"draft bulk empty selection", gqlErr("SEARCH_REPLACE_NO_SELECTION"), exitcode.Usage},
		{"draft bulk empty fields", gqlErr("SEARCH_REPLACE_NO_FIELDS"), exitcode.Usage},
		{"draft bulk bad limit", gqlErr("SEARCH_REPLACE_BAD_LIMIT"), exitcode.Usage},
		{"draft bulk missing plan", gqlErr("SEARCH_REPLACE_PLAN_REQUIRED"), exitcode.Usage},
		{"spec corpus encrypted", gqlErr("SPEC_CORPUS_ENCRYPTED_UNSUPPORTED"), exitcode.Conflict},
		{"template not found", gqlErr("MEMORY_CONFIG_TEMPLATE_NOT_FOUND"), exitcode.NotFound},
		{"no server row: an operator's fix, the generic 1", gqlErr("HADRON_SERVER_NOT_CONFIGURED"), exitcode.Error},
		{"provider not configured on this server: an operator's fix, the generic 1 (cli#1352)", gqlErr("CONNECTION_PROVIDER_NOT_CONFIGURED"), exitcode.Error},
		// #619 — the permission-denied class. Both reached scripts as the
		// generic 1 before exitcode.Forbidden existed.
		{"forbidden", gqlErr("FORBIDDEN"), exitcode.Forbidden},
		{"permission denied (shared cli#1530)", gqlErr("PERMISSION_DENIED"), exitcode.Forbidden},
		{"channel host not writable", gqlErr("CHANNEL_HOST_NOT_WRITABLE"), exitcode.Forbidden},
		{"guarded write conflict", gqlErr("NODE_WRITE_CONFLICT"), exitcode.Conflict},  // cli#738
		{"ledger replay conflict", gqlErr("IDEMPOTENCY_CONFLICT"), exitcode.Conflict}, // cli#3071
		{"transfer stale preview", gqlErr("STALE_TRANSFER_PREVIEW"), exitcode.Conflict},
		{"transfer dependents", gqlErr("MEMORY_TRANSFER_DEPENDENTS"), exitcode.Conflict},
		{"transfer class required", gqlErr("MEMORY_TRANSFER_CLASS_REQUIRED"), exitcode.Usage},
		{"transfer user target refused", gqlErr("MEMORY_TRANSFER_USER_TARGET_UNSUPPORTED"), exitcode.Usage},
		{"transfer unsupported class", gqlErr("UNSUPPORTED_MEMORY_CLASS"), exitcode.Usage},
		{"transfer invalid member reset", gqlErr("MEMORY_TRANSFER_MEMBER_RESET_INVALID"), exitcode.Usage},
		{"transfer same owner", gqlErr("MEMORY_TRANSFER_SAME_OWNER"), exitcode.Usage},
		{"transfer group owner required", gqlErr("MEMORY_TRANSFER_GROUP_OWNER_REQUIRED"), exitcode.Conflict},
		{"transfer encrypted source", gqlErr("ENCRYPTED_MEMORY_TRANSFER_UNSUPPORTED"), exitcode.Conflict},
		{"transfer target handle missing", gqlErr("TARGET_HANDLE_REQUIRED"), exitcode.Conflict},
		// #1353 team attention (hadron-server#1362).
		{"attention pilot gate", gqlErr("FEATURE_NOT_AVAILABLE"), exitcode.Forbidden},
		{"attention token invalid", gqlErr("INVALID_ATTENTION_TOKEN"), exitcode.Usage},
		{"attention page invalid", gqlErr("INVALID_ATTENTION_PAGE"), exitcode.Usage},
		{"switchover proof invalid", gqlErr("INVALID_SWITCHOVER_PROOF"), exitcode.Usage},
		{"since now refused", gqlErr("SWITCHOVER_CONFIRMATION_REQUIRED"), exitcode.Usage},
		{"mark-read past the head", gqlErr("SEQ_BEYOND_WATERMARK"), exitcode.Usage},
		{"attention token stale", gqlErr("ATTENTION_TOKEN_STALE"), exitcode.Conflict},
		{"attention page stale", gqlErr("TEAM_ATTENTION_STALE_PAGE"), exitcode.Conflict},
		{"switchover proof stale", gqlErr("SWITCHOVER_PROOF_STALE"), exitcode.Conflict},
		{"signing preview stale", gqlErr("BOOT_PROMPT_SIGNING_PREVIEW_STALE"), exitcode.Conflict},
		{"signing not configured stays an operator state", gqlErr("BOOT_PROMPT_SIGNING_NOT_CONFIGURED"), exitcode.Error},
		// These two ride the existing _REQUIRED / _TOO_LARGE suffix rules.
		{"attention scope too large", gqlErr("TEAM_ATTENTION_SCOPE_TOO_LARGE"), exitcode.Usage},
		// NOT Forbidden, and each for its own reason, so a later reader does
		// not "complete the family" by mapping them:
		//   HOST_MEMORY_NOT_WRITABLE is a RegisterDisclosure ENUM member — a
		//   rendered explanation, never an extensions.code — so a
		//   `_NOT_WRITABLE` suffix rule would document an unobservable exit.
		//   LOC_PROTECTED is a WRONG-DOOR refusal, not a permission one: the
		//   caller may have full write access and used the wrong operation
		//   ("only its own operations may delete"), so "ask someone for
		//   access" would be the wrong next action.
		{"host memory not writable is an enum member, not a code", gqlErr("HOST_MEMORY_NOT_WRITABLE"), exitcode.Error},
		// cli#727 (Holger, team chat #1697): LOC_PROTECTED — a wrong-door or
		// reserved-address refusal — exits 2 like ROLE_GOVERNED. Every remedy
		// is a different tool, no route, or recreating a deleted Channel; none
		// is a permission or a transient.
		{"loc protected is a wrong door, not a permission boundary", gqlErr("LOC_PROTECTED"), exitcode.Usage},
		// cli#721: the server's governed-kind refusal. Usage, like the CLI's
		// own refusal of the two-kind case (api.UpdateNodeByKind, cli#714) —
		// never Forbidden: the caller may hold full write access.
		{"role governed is a governed-kind wrong door, like the CLI's refusal", gqlErr("ROLE_GOVERNED"), exitcode.Usage},
		// TEAM_ROLE_EXISTS is spelled without the _ALREADY_ the suffix rule
		// matches, so it needs the explicit case. Its register-invariant
		// siblings (TEAM_ROLE_IN_USE, _NAME_MINTED, _NAME_DUPLICATE,
		// _NAME_OUT_OF_RANGE, _STALE) went with the register itself
		// (hadron-server#1050) — pinning an exit code for a refusal the server
		// cannot produce documents a contract nobody can exercise.
		{"role exists", gqlErr("TEAM_ROLE_EXISTS"), exitcode.Conflict},
		{"team chat invalid head is uniformly concealed", gqlErr("TEAM_CHAT_TEAM_HEAD_INVALID"), exitcode.NotFound},
		{"team chat metadata is forbidden", gqlErr("TEAM_CHAT_TEAM_METADATA_FORBIDDEN"), exitcode.Forbidden},
		{"team chat duplicate", gqlErr("TEAM_CHAT_DUPLICATE"), exitcode.Conflict},
		{"team chat post rate limited", gqlErr("TEAM_CHAT_POST_RATE_LIMITED"), exitcode.Conflict},
		{"team chat body too large", gqlErr("TEAM_CHAT_BODY_TOO_LARGE"), exitcode.Usage},
		{"team chat search query length", gqlErr("TEAM_CHAT_SEARCH_QUERY_LENGTH"), exitcode.Usage},
		{"team chat search cursor invalid", gqlErr("TEAM_CHAT_SEARCH_CURSOR_INVALID"), exitcode.Usage},
		{"team chat search encrypted", gqlErr("TEAM_CHAT_SEARCH_ENCRYPTED"), exitcode.Conflict},
		{"worker external attribution needs an explicit input", gqlErr("WORKER_EXTERNAL_ATTRIBUTION_UNCONFIRMED"), exitcode.Usage},
		// #608: a duplicate node loc. PascalCase, because the server stamps this
		// extensions.code from an Error CLASS NAME rather than from the
		// SCREAMING_SNAKE vocabulary — so it matches no prefix, suffix or literal
		// above and fell through to the generic 1. Observed on the wire from both
		// `createNode` and `authorProtectedNode`, which return it identically.
		{"duplicate node loc", gqlErr("NodeLocConflictError"), exitcode.Conflict},
		// The negative half, and it is the point of the literal case: the other
		// four conflict-shaped PascalCase class names on the server are NOT
		// mapped, because a class name only becomes a wire code where a resolver
		// stamps it and none of these has been observed doing so. Pinning them
		// would document exit codes no caller may ever observe. If one is later
		// measured on the wire, move it up — do not invent a *ConflictError suffix
		// family, which would map all 93 of that shape sight unseen.
		{"unobserved conflict-shaped code stays generic", gqlErr("PositionConflictError"), exitcode.Error},
		// hadron-server#1050: a nameless cast. `worker cast` refuses this
		// locally with the remedy, so the mapping covers the paths that do not
		// — exit 1 for a plainly-fixable input would read as a server fault.
		{"name required", gqlErr("WORKER_NAME_REQUIRED"), exitcode.Usage},
		// hadron-cli#487 / cor:agt:020:09: a name held by another person is a
		// state conflict like its WORKER_ neighbours — retrying cannot change
		// it, with or without --force. It needs the explicit case: the suffix
		// rules above match _TAKEN, and HELD is precisely the thing that is
		// not taken.
		{"held", gqlErr("WORKER_HELD"), exitcode.Conflict},
		// hadron-cli#1087 (R222): a typed-in role beside an agent. The caller
		// fixes it by dropping the role, so it is a usage error, not a conflict.
		{"role override refused", gqlErr("WORKER_ROLE_OVERRIDE_REFUSED"), exitcode.Usage},
		{"taken", gqlErr("WORKER_TAKEN"), exitcode.Conflict},
		// The agent-task surface (hadron-cli#830): permission refusals are 8,
		// state transitions the caller must wait out are 5, fixable inputs
		// are 2, and the no-binding refusal names the caller's own fix.
		{"task not owner", gqlErr("TASK_NOT_OWNER"), exitcode.Forbidden},
		{"task not finished", gqlErr("TASK_NOT_FINISHED"), exitcode.Conflict},
		{"task finding missing", gqlErr("TASK_FINDING_NOT_FOUND"), exitcode.NotFound},
		{"task not assignee", gqlErr("TASK_NOT_ASSIGNEE"), exitcode.Forbidden},
		{"worked-from refs invalid (cli#2514)", gqlErr("TASK_ROLE_TASK_REFS_INVALID"), exitcode.Usage},
		{"alarm not in chain", gqlErr("ALARM_NOT_IN_CHAIN"), exitcode.Forbidden},
		// cli#3099 (server#4531, cor:agt:050:34): a team.dark alarm has no
		// chain and is never acknowledged — the eventId names an event whose
		// kind no acknowledgement fits, like NOT_AN_ALARM below, so the caller
		// fixes it by acking a different alarm, not by waiting or escalating.
		{"alarm not acknowledgeable (cli#3099)", gqlErr("ALARM_NOT_ACKNOWLEDGEABLE"), exitcode.Usage},
		{"worker leave alone not permitted", gqlErr("WORKER_LEAVE_ALONE_NOT_PERMITTED"), exitcode.Forbidden},
		{"availability not permitted", gqlErr("AVAILABILITY_NOT_PERMITTED"), exitcode.Forbidden},
		// #871: host operations and the host:operate grant.
		{"host op not permitted", gqlErr("HOST_OPERATION_NOT_PERMITTED"), exitcode.Forbidden},
		{"host op type unknown", gqlErr("HOST_OPERATION_TYPE_UNKNOWN"), exitcode.Usage},
		{"host op not issuable", gqlErr("HOST_OPERATION_NOT_ISSUABLE"), exitcode.Usage},
		{"bad host op args", gqlErr("BAD_HOST_OPERATION_ARGS"), exitcode.Usage},
		{"host not found", gqlErr("HOST_NOT_FOUND"), exitcode.NotFound},
		{"key scope host conflict", gqlErr("APP_KEY_SCOPE_HOST_CONFLICT"), exitcode.Conflict},
		{"task blocked", gqlErr("TASK_BLOCKED"), exitcode.Conflict},
		{"task blocker cycle", gqlErr("TASK_BLOCKER_CYCLE"), exitcode.Conflict},
		{"task invalid transition", gqlErr("TASK_INVALID_TRANSITION"), exitcode.Conflict},
		{"task ended", gqlErr("TASK_ENDED"), exitcode.Conflict},
		{"seat verdict required", gqlErr("SEAT_VERDICT_REQUIRED"), exitcode.Conflict},                   // cli#3209
		{"memory urn conflict", gqlErr("MEMORY_URN_CONFLICT"), exitcode.Conflict},                       // cli#3184
		{"app memory slug fixed", gqlErr("APP_MEMORY_SLUG_FIXED"), exitcode.Usage},                      // cli#3280
		{"retired grant door", gqlErr("DOOR_RETIRED"), exitcode.Usage},                                  // cli#3319: hadron-server#5404
		{"secret change app limit", gqlErr("SECRET_CHANGE_APP_LIMIT"), exitcode.Conflict},               // cli#3280
		{"secret change requester limit", gqlErr("SECRET_CHANGE_REQUESTER_LIMIT"), exitcode.Conflict},   // cli#3305: the sibling cap's class
		{"app user memory already exists", gqlErr("APP_USER_MEMORY_ALREADY_EXISTS"), exitcode.Conflict}, // cli#3184 (the _ALREADY_EXISTS suffix rule)
		{"alarm already acknowledged", gqlErr("ALARM_ALREADY_ACKNOWLEDGED"), exitcode.Conflict},
		{"app uninstalled", gqlErr("APP_UNINSTALLED"), exitcode.Conflict},
		{"app deleted", gqlErr("APP_DELETED"), exitcode.Conflict},
		{"app urn in use", gqlErr("APP_URN_IN_USE"), exitcode.Conflict},
		{"properties not an object", gqlErr("PROPERTIES_NOT_AN_OBJECT"), exitcode.Usage},
		{"properties too large", gqlErr("PROPERTIES_TOO_LARGE"), exitcode.Usage},
		{"properties schema violation", gqlErr("PROPERTIES_SCHEMA_VIOLATION"), exitcode.Usage},
		{"properties schema unusable", gqlErr("PROPERTIES_SCHEMA_UNUSABLE"), exitcode.Conflict},
		{"task owner invalid", gqlErr("TASK_OWNER_INVALID"), exitcode.Usage},
		{"task assignee invalid", gqlErr("TASK_ASSIGNEE_INVALID"), exitcode.Usage},
		{"task child owner mismatch", gqlErr("TASK_CHILD_OWNER_MISMATCH"), exitcode.Usage},
		{"not an alarm", gqlErr("NOT_AN_ALARM"), exitcode.Usage},
		{"session not bound", gqlErr("SESSION_NOT_BOUND"), exitcode.Usage},
		{"task not found", gqlErr("TASK_NOT_FOUND"), exitcode.NotFound},
		{"alarm not found", gqlErr("ALARM_NOT_FOUND"), exitcode.NotFound},
		// hadron-cli#522 / hadron-server#1084: the hold is not what the caller
		// asserted, so the release they described is not the one that would
		// happen. A state conflict like its neighbours, and it needs the
		// EXPLICIT case — there is no _STALE suffix rule, deliberately, since
		// inventing that family would map codes nobody has defined.
		//
		// Pinned HERE rather than through a command, because `worker release`
		// intercepts this code before MapError ever sees it — it turns the
		// refusal into an informed retry. A mutation run showed the mapping
		// survives being deleted with every command-level test still green, so
		// without this row it is a line of setup rather than a guard. It earns
		// its place as the general contract: exit codes are documented, and a
		// future caller that does NOT intercept must still get 5 rather than 1.
		{"hold stale", gqlErr("WORKER_HOLD_STALE"), exitcode.Conflict},
		{"casting stale", gqlErr("WORKER_CASTING_STALE"), exitcode.Conflict},
		{"agent unchanged", gqlErr("WORKER_AGENT_UNCHANGED"), exitcode.Conflict},
		{"agent has no role", gqlErr("WORKER_AGENT_HAS_NO_ROLE"), exitcode.Conflict},
		{"no extension", gqlerror.List{{Message: "boom"}}, exitcode.Error},
		{"plain", errors.New("network down"), exitcode.Error},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := exitcode.FromError(MapError(tt.err))
			if got != tt.want {
				t.Errorf("MapError() exit code = %d, want %d", got, tt.want)
			}
		})
	}
}

// #239: DescendantCount extracts extensions.count from a NODE_HAS_DESCENDANTS
// error (JSON numbers arrive as float64), and returns -1 for anything else.
func TestDescendantCount(t *testing.T) {
	withCount := gqlerror.List{{
		Message:    "has descendants",
		Extensions: map[string]any{"code": "NODE_HAS_DESCENDANTS", "count": float64(7)},
	}}
	if got := DescendantCount(withCount); got != 7 {
		t.Errorf("count = %d, want 7", got)
	}
	noCount := gqlerror.List{{Message: "x", Extensions: map[string]any{"code": "NODE_HAS_DESCENDANTS"}}}
	if got := DescendantCount(noCount); got != -1 {
		t.Errorf("missing count should be -1, got %d", got)
	}
	negCount := gqlerror.List{{Message: "x", Extensions: map[string]any{"code": "NODE_HAS_DESCENDANTS", "count": float64(-5)}}}
	if got := DescendantCount(negCount); got != -1 {
		t.Errorf("negative count should be treated as -1, got %d", got)
	}
	if got := DescendantCount(gqlErr("BAD_USER_INPUT")); got != -1 {
		t.Errorf("wrong code should be -1, got %d", got)
	}
	if got := DescendantCount(errors.New("plain")); got != -1 {
		t.Errorf("plain error should be -1, got %d", got)
	}
}

// A curated command hitting a schema-validation failure (the CLI and server
// disagree on the schema) gets one actionable, direction-NEUTRAL line — not the
// raw envelope — and includes the server's message (#136).
func TestMapErrorSchemaSkewMessage(t *testing.T) {
	err := MapError(gqlErr("GRAPHQL_VALIDATION_FAILED"))
	if err == nil || !strings.Contains(err.Error(), "out of sync") {
		t.Fatalf("validation code should map to a version-skew hint, got %v", err)
	}
	// The hint must not push a CLI upgrade as the only remedy — a newer CLI vs an
	// older self-hosted server needs the server updated instead.
	if !strings.Contains(err.Error(), "self-hosted") {
		t.Errorf("skew hint should be direction-neutral (mention the server side), got %v", err)
	}
	if got := exitcode.FromError(err); got != exitcode.Usage {
		t.Errorf("exit code = %d, want Usage", got)
	}

	// Older servers may omit the code and only send the message.
	listErr := gqlerror.List{{Message: `Cannot query field "myMemories" on type "Query"`}}
	e := MapError(listErr)
	if e == nil || !strings.Contains(e.Error(), "out of sync") {
		t.Errorf(`"Cannot query field" should map to a version-skew hint, got %v`, e)
	}
	if !strings.Contains(e.Error(), "myMemories") {
		t.Errorf("skew hint should surface the server message, got %v", e)
	}
}

// A 400 HTTPError carrying a validation error is treated as skew too.
func TestMapErrorSchemaSkewFromHTTP400(t *testing.T) {
	he := &graphql.HTTPError{
		StatusCode: 400,
		Response:   graphql.Response{Errors: gqlerror.List{{Message: `Cannot query field "x"`}}},
	}
	e := MapError(he)
	if e == nil || !strings.Contains(e.Error(), "out of sync") {
		t.Fatalf("a 400 validation error should map to a version-skew hint, got %v", e)
	}
}

// A normal BAD_USER_INPUT must NOT be reframed as a version-skew error.
func TestMapErrorNonSkewUnchanged(t *testing.T) {
	e := MapError(gqlErr("BAD_USER_INPUT"))
	if strings.Contains(e.Error(), "out of sync") {
		t.Errorf("BAD_USER_INPUT should not be reframed as schema skew, got %v", e)
	}
	if got := exitcode.FromError(e); got != exitcode.Usage {
		t.Errorf("BAD_USER_INPUT should stay Usage, got %d", got)
	}
}

// The raw-body message fallback must honor backslash escapes: an embedded \"
// must not truncate the extracted message (Gemini #146 review).
func TestFirstGraphQLMessageUnescapes(t *testing.T) {
	raw := errors.New(`returned error 400: {"errors":[{"message":"Cannot query field \"myMemories\" on type \"Query\""}]}`)
	got := firstGraphQLMessage(raw)
	want := `Cannot query field "myMemories" on type "Query"`
	if got != want {
		t.Errorf("firstGraphQLMessage() = %q, want %q", got, want)
	}
}

// WorkerHeldDetail reads the hold off the extensions, which is the contract
// (cor:agt:020:09) — the message narration is not. The two server paths that
// raise this code send DIFFERENT field sets, and the thinner one is not an
// error case: the compare-and-set inside the session-creating transaction
// refuses the loser of an ordinary race with workerId and heldBy alone.
func TestWorkerHeldDetail(t *testing.T) {
	full := gqlerror.List{{
		Message: "held",
		Extensions: map[string]any{
			"code": "WORKER_HELD", "workerId": "wkr1", "heldBy": "u-dara",
			"heldByName": "dara", "heldAt": "2026-08-20T09:00:00Z",
		},
	}}
	d, ok := WorkerHeldDetail(full)
	if !ok {
		t.Fatal("WORKER_HELD must be recognized")
	}
	if d.WorkerID != "wkr1" || d.HolderID != "u-dara" || d.HeldAt != "2026-08-20T09:00:00Z" {
		t.Errorf("payload not extracted: %+v", d)
	}
	if got := d.Holder(); got != "dara" {
		t.Errorf("Holder() = %q, want the resolved name", got)
	}

	// The race path: no heldByName, no heldAt. Holder() falls back to the id
	// rather than going empty, which is what keeps the refusal actionable.
	reduced := gqlerror.List{{
		Message:    "held",
		Extensions: map[string]any{"code": "WORKER_HELD", "workerId": "wkr1", "heldBy": "u-dara"},
	}}
	d2, ok := WorkerHeldDetail(reduced)
	if !ok {
		t.Fatal("the reduced payload is still WORKER_HELD")
	}
	if d2.HolderName != "" || d2.HeldAt != "" {
		t.Errorf("absent fields must stay absent, not be invented: %+v", d2)
	}
	if got := d2.Holder(); got != "u-dara" {
		t.Errorf("Holder() = %q, want the heldBy fallback", got)
	}

	// WORKER_TAKEN is the refusal HELD is forever confused with (#487); the
	// two extractors must not answer for each other, or the CLI would offer a
	// takeover for a hold and a cast-your-own for a live session.
	taken := gqlerror.List{{
		Message:    "taken",
		Extensions: map[string]any{"code": "WORKER_TAKEN", "workerId": "wkr1", "sessionId": "s1"},
	}}
	if _, ok := WorkerHeldDetail(taken); ok {
		t.Error("WORKER_TAKEN must not read as WORKER_HELD")
	}
	if _, ok := WorkerTakenDetail(full); ok {
		t.Error("WORKER_HELD must not read as WORKER_TAKEN")
	}
	if _, ok := WorkerHeldDetail(errors.New("network down")); ok {
		t.Error("a plain error is not a hold")
	}
	if d, ok := WorkerHeldDetail(gqlErr("WORKER_HELD")); !ok || d.Holder() != "" {
		t.Errorf("a bare code carries no holder, and must not fabricate one: %+v %v", d, ok)
	}
}

// WORKER_HOLD_STALE's extensions, and the one distinction that decides whether
// the CLI offers a retry or reports the name already free.
//
// `heldByUserId: null` is a REAL ANSWER — the name is held by nobody now —
// and it must not read as a holder whose id happens to be empty. Both decode
// to "" through a bare type assertion, which is why Held is a separate field.
func TestWorkerHoldStaleDetail(t *testing.T) {
	held := gqlerror.List{{
		Message:    "stale",
		Extensions: map[string]any{"code": "WORKER_HOLD_STALE", "workerId": "wkr1", "heldByUserId": "u-gil"},
	}}
	d, ok := WorkerHoldStaleDetail(held)
	if !ok || d.WorkerID != "wkr1" || d.HolderID != "u-gil" || !d.Held {
		t.Errorf("a named holder must come through: %+v ok=%v", d, ok)
	}

	// Present-and-null: unheld NOW. The caller asserted a holder and that hold
	// was released underneath them, so there is nothing left to release.
	unheld := gqlerror.List{{
		Message:    "stale",
		Extensions: map[string]any{"code": "WORKER_HOLD_STALE", "workerId": "wkr1", "heldByUserId": nil},
	}}
	d, ok = WorkerHoldStaleDetail(unheld)
	if !ok {
		t.Fatal("a null holder is still a WORKER_HOLD_STALE")
	}
	if d.Held || d.HolderID != "" {
		t.Errorf("null means unheld now, not a holder: %+v", d)
	}

	// An ABSENT key is not a null one (PR #524 review, Copilot). Both fail a
	// bare type assertion, and they mean opposite things: null is a definite
	// "held by nobody now" that sends the caller down the
	// nothing-left-to-release path, while absent means the payload cannot be
	// read at all. Answering false there would state a fact nobody sent.
	//
	// ok=false drops the caller into ordinary error handling, where MapError
	// turns the code into a Conflict carrying the server's own message — which
	// is the path the WORKER_HOLD_STALE row in TestMapError above pins.
	missing := gqlerror.List{{
		Message:    "stale",
		Extensions: map[string]any{"code": "WORKER_HOLD_STALE", "workerId": "wkr1"},
	}}
	if d, ok := WorkerHoldStaleDetail(missing); ok {
		t.Errorf("an absent heldByUserId is uninterpretable, not 'unheld now': %+v", d)
	}
	// A wrong TYPE is the same class — a number or an object is not an answer.
	wrongType := gqlerror.List{{
		Message:    "stale",
		Extensions: map[string]any{"code": "WORKER_HOLD_STALE", "workerId": "wkr1", "heldByUserId": 42},
	}}
	if d, ok := WorkerHoldStaleDetail(wrongType); ok {
		t.Errorf("a non-string heldByUserId is uninterpretable: %+v", d)
	}

	// A different code must not be read as this one — the mistake that maps a
	// refusal onto the wrong remedy.
	if _, ok := WorkerHoldStaleDetail(gqlErr("WORKER_HELD")); ok {
		t.Error("WORKER_HELD must not read as WORKER_HOLD_STALE — different refusals, different remedies")
	}
	if _, ok := WorkerHoldStaleDetail(errors.New("network down")); ok {
		t.Error("a plain error is not a typed refusal")
	}
}

// EndRefusedBeforeCommit is deliberately ONE code, and the asymmetry is the
// design (PR #528 review, Codex, twice).
//
// Saying "may not have been recorded" when it definitely was not is harmless —
// the remedy is identical, since one stint records one handoff. Saying "was NOT
// recorded" when it WAS is the worst sentence the command can print, and would
// make a later retry failure look like confirmation of data loss.
//
// So: only a spec-backed guarantee earns the definite wording. cor:agt:020:10
// says a failed handoff write refuses the end; nothing else here proves a
// refusal, because GraphQL can return data with errors after a commit, and
// null-bubbling can null the payload after one too.
func TestEndRefusedBeforeCommit(t *testing.T) {
	if !EndRefusedBeforeCommit(gqlErr("HANDOFF_WRITE_FAILED")) {
		t.Error("the one spec-backed refusal must earn the definite wording")
	}
	// A transport failure is the case the ambiguity exists for.
	if EndRefusedBeforeCommit(errors.New("connection reset")) {
		t.Error("a lost reply proves nothing about what committed")
	}
	// Any other code stays ambiguous: it may have been raised AFTER the write.
	for _, code := range []string{"INTERNAL_SERVER_ERROR", "UNAUTHENTICATED", "NOT_FOUND", ""} {
		if EndRefusedBeforeCommit(gqlErr(code)) {
			t.Errorf("%q is not a proof of pre-commit refusal", code)
		}
	}
	// A MIXED envelope keeps the whole answer ambiguous: one unrecognized error
	// beside the known one means something else also went wrong, and the "one
	// recognized code" reasoning no longer covers the response.
	mixed := gqlerror.List{
		{Message: "handoff", Extensions: map[string]any{"code": "HANDOFF_WRITE_FAILED"}},
		{Message: "and something else", Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR"}},
	}
	if EndRefusedBeforeCommit(mixed) {
		t.Error("an unrecognized error beside the known one must not be read as a clean refusal")
	}
}

// httpErrWithCode builds a non-200 HTTPError whose body still carries a typed
// GraphQL envelope (extensions.code) — the #563 case.
func httpErrWithCode(status int, code string) error {
	he := &graphql.HTTPError{StatusCode: status}
	if code != "" {
		he.Response = graphql.Response{Errors: gqlerror.List{{Message: "boom", Extensions: map[string]any{"code": code}}}}
	}
	return he
}

// #563: a non-200 that carries a typed envelope is classified by the code, not
// the status — matching `hadron api`'s raw path. Without an envelope the status
// still decides.
func TestMapErrorPrefersEnvelopeCodeOverHTTPStatus(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		// code-based answer DIFFERS from the status-based one — the whole point.
		{"403 + WORKER_TAKEN → Conflict, not the 403 generic Error", httpErrWithCode(403, "WORKER_TAKEN"), exitcode.Conflict},
		{"404 + BAD_USER_INPUT → Usage, not the 404 NotFound", httpErrWithCode(404, "BAD_USER_INPUT"), exitcode.Usage},
		{"400 + BAD_USER_INPUT (not skew) → Usage, not the generic Error", httpErrWithCode(400, "BAD_USER_INPUT"), exitcode.Usage},
		{"403 + a _NOT_FOUND code → NotFound", httpErrWithCode(403, "WORKER_NOT_FOUND"), exitcode.NotFound},
		// no envelope: the status still decides (unchanged behaviour).
		{"403 plain → Error", httpErrWithCode(403, ""), exitcode.Error},
		{"401 plain → AuthRequired", httpErrWithCode(401, ""), exitcode.AuthRequired},
		{"404 plain → NotFound", httpErrWithCode(404, ""), exitcode.NotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := exitcode.FromError(MapError(tc.err)); got != tc.want {
				t.Errorf("MapError → exit %d, want %d", got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// #566 — the rendered message carries the SERVER's words and nothing else.
// ---------------------------------------------------------------------------

// wireErr builds a GraphQL error the way a response actually carries one: a
// clean message, with the document location and field path as separate fields.
// genqlient renders those three into `input:<line>: <path> <message>`, which is
// the leak under test — so every case below has a raw rendering that differs
// from the message, and an assertion that the difference is gone.
func wireErr(msg, path string, line int) error {
	e := &gqlerror.Error{Message: msg}
	if line > 0 {
		e.Locations = []gqlerror.Location{{Line: line, Column: 5}}
	}
	if path != "" {
		e.Path = ast.Path{ast.PathName(path)}
	}
	return gqlerror.List{e}
}

func TestMapErrorRendersTheServerMessageOnly(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			// The issue's own example, and the reason it was filed.
			name: "location and path",
			err:  wireErr(`workers URN "hadron-dev-team" is not fully qualified.`, "workers", 3),
			want: `workers URN "hadron-dev-team" is not fully qualified.`,
		},
		{
			// NO locations and NO path still leaked, because Error() writes the
			// filename and ": " unconditionally — it rendered `input: <msg>`.
			// This is the case the issue missed: the leak is universal, not
			// conditional on the server sending a location.
			name: "no location, no path",
			err:  wireErr("memory not found", "", 0),
			want: "memory not found",
		},
		{
			// A message that itself starts with "input:" — indistinguishable
			// from the prefix to anything parsing the rendered string, and
			// trivial for a structured read.
			name: "message that begins with the prefix token",
			err:  wireErr("input: must be an object", "createNode", 2),
			want: "input: must be an object",
		},
		{
			// Several refusals in one response: joined, because showing one
			// hides the rest and the caller fixes half the problem.
			name: "two errors are both shown",
			err: gqlerror.List{
				{Message: "first is wrong", Locations: []gqlerror.Location{{Line: 3}}},
				{Message: "second is wrong", Locations: []gqlerror.Location{{Line: 4}}},
			},
			want: "first is wrong; second is wrong",
		},
		{
			// Carried inside a non-200. This one leaks DIFFERENTLY and worse:
			// `graphql.HTTPError.Error()` renders `returned error 404: <the
			// entire raw JSON body>`, so the user is shown the wire response.
			// Found by the premise guard below rejecting the fixture — the
			// issue assumed every path leaked the same `input:N:` prefix, and
			// this one never did. Same remedy reaches it, because the cleaning
			// keys on the envelope rather than on the prefix.
			name: "envelope inside an HTTPError",
			err: &graphql.HTTPError{
				StatusCode: 404,
				Response: graphql.Response{Errors: gqlerror.List{
					{Message: "no such node", Locations: []gqlerror.Location{{Line: 7}}, Path: ast.Path{ast.PathName("nodeById")}},
				}},
			},
			want: "no such node",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The premise: the RAW error really does render something other
			// than the server's sentence. Without this the test could pass
			// against a fixture that never leaked, which would make it a check
			// that cannot fail — and it earned its keep, rejecting the
			// HTTPError fixture above and exposing that that path leaks the
			// whole JSON body rather than the prefix.
			if raw := tc.err.Error(); raw == tc.want {
				t.Fatalf("fixture does not reproduce any leak — raw rendering is already %q", raw)
			}
			got := MapError(tc.err).Error()
			if got != tc.want {
				t.Errorf("MapError message = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, "input:") && !strings.HasPrefix(tc.want, "input:") {
				t.Errorf("genqlient's location prefix survived: %q", got)
			}
		})
	}
}

// Wrapping, not replacing. Every extensions reader documented as "call it
// BEFORE MapError wraps" depends on the chain surviving — if cleaning replaced
// the error, each of them would become a silent always-false rather than a
// visible failure.
func TestMapErrorKeepsTheErrorChainReachable(t *testing.T) {
	orig := gqlerror.List{{
		Message:    "worker is held",
		Locations:  []gqlerror.Location{{Line: 3}},
		Path:       ast.Path{ast.PathName("startSession")},
		Extensions: map[string]any{"code": "WORKER_HELD", "heldBy": "u1", "heldByName": "holger"},
	}}
	mapped := MapError(orig)

	if !strings.Contains(mapped.Error(), "worker is held") || strings.Contains(mapped.Error(), "input:") {
		t.Errorf("message not cleaned: %q", mapped.Error())
	}
	var list gqlerror.List
	if !errors.As(mapped, &list) {
		t.Fatal("the gqlerror.List must still be reachable through the wrapped chain")
	}
	if !HasErrorCode(mapped, "WORKER_HELD") {
		t.Error("HasErrorCode must still see the code after wrapping")
	}
	if d, ok := WorkerHeldDetail(mapped); !ok || d.Holder() != "holger" {
		t.Errorf("WorkerHeldDetail through the chain = %+v, ok=%v", d, ok)
	}
}

// An error with no GraphQL message keeps its own text — there is no server
// sentence to prefer, and blanking it would lose the only diagnosis there is.
func TestMapErrorLeavesNonGraphQLErrorsAlone(t *testing.T) {
	if got := MapError(errors.New("connection reset by peer")).Error(); got != "connection reset by peer" {
		t.Errorf("plain error rewritten: %q", got)
	}
	// A non-200 whose body carried no parsable envelope: the HTTPError's own
	// rendering is all there is.
	httpErr := &graphql.HTTPError{StatusCode: 502}
	if got := MapError(httpErr).Error(); !strings.Contains(got, "502") {
		t.Errorf("HTTPError text should survive when there is no envelope: %q", got)
	}
}

func TestServerMessageHelpers(t *testing.T) {
	err := gqlerror.List{
		{Message: "one", Locations: []gqlerror.Location{{Line: 1}}},
		{Message: "two"},
	}
	if got := ServerMessage(err); got != "one" {
		t.Errorf("ServerMessage = %q, want %q", got, "one")
	}
	if got := ServerMessages(err); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Errorf("ServerMessages = %#v", got)
	}
	// No envelope: empty, which is the caller's signal to fall back.
	if got := ServerMessage(errors.New("nope")); got != "" {
		t.Errorf("ServerMessage on a plain error = %q, want empty", got)
	}
}

// PR #581 review, Codex P2: genqlient SYNTHESISES a one-entry error list
// holding the whole body when it cannot parse one (internal/api/client.go), and
// bearerDoer only intercepts 5xx — so a proxy's HTML 401/403/404 arrives here
// looking like a GraphQL envelope. Cleaning it would emit raw HTML and lose the
// status, which is worse than the prefix #566 removes: the reader loses the one
// fact saying a proxy answered rather than the API.
func TestMapErrorKeepsTheStatusForASynthesisedEnvelope(t *testing.T) {
	html := "<html><head><title>404 Not Found</title></head><body>nginx</body></html>"
	synth := &graphql.HTTPError{
		StatusCode: 404,
		Response:   graphql.Response{Errors: gqlerror.List{{Message: html}}},
	}
	got := MapError(synth).Error()
	if !strings.Contains(got, "404") {
		t.Errorf("the HTTP status must survive a non-JSON body: %q", got)
	}
	if got == html {
		t.Errorf("a synthesised entry must not be rendered as a server sentence: %q", got)
	}
	// The exit code is unchanged by the guard — it is about the MESSAGE.
	if code := exitcode.FromError(MapError(synth)); code != exitcode.NotFound {
		t.Errorf("a 404 still maps to exit 4, got %d", code)
	}
}

// The guard must not catch a REAL envelope inside a non-200 — that is the case
// #566 is about, and the one most refusals actually take. Pinned in both
// directions so the fix for Codex's finding cannot quietly undo the feature.
func TestMapErrorStillCleansAGenuineEnvelopeInsideANon200(t *testing.T) {
	for _, tc := range []struct {
		name string
		errs gqlerror.List
	}{
		{"carries extensions", gqlerror.List{{Message: "no such node", Extensions: map[string]any{"code": "NODE_NOT_FOUND"}}}},
		{"carries a location", gqlerror.List{{Message: "no such node", Locations: []gqlerror.Location{{Line: 3}}}}},
		{"carries a path", gqlerror.List{{Message: "no such node", Path: ast.Path{ast.PathName("nodeById")}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &graphql.HTTPError{StatusCode: 404, Response: graphql.Response{Errors: tc.errs}}
			if got := MapError(err).Error(); got != "no such node" {
				t.Errorf("a real envelope must still be cleaned, got %q", got)
			}
		})
	}
}

// The MCP-only mapping (#681) appends a remedy, but it must not make this one
// error class opaque (PR #683 review, @codex): the chain stays reachable like
// every other mapped GraphQL error, in both shapes the refusal arrives in.
func TestMapErrorMCPOnlyKeepsTheErrorChainReachable(t *testing.T) {
	refusal := gqlerror.List{{
		Message:    "This OAuth credential is limited to the MCP surface.",
		Extensions: map[string]any{"code": "FORBIDDEN"},
	}}
	// The LIVE /graphql shape: Apollo prefixes the context error (#681 reopened).
	live := gqlerror.List{{
		Message:    "Context creation failed: This OAuth credential is limited to the MCP surface.",
		Extensions: map[string]any{"code": "FORBIDDEN"},
	}}
	for name, orig := range map[string]error{
		"list":          refusal,
		"http 500":      &graphql.HTTPError{StatusCode: 500, Response: graphql.Response{Errors: refusal}},
		"live http 500": &graphql.HTTPError{StatusCode: 500, Response: graphql.Response{Errors: live}},
	} {
		t.Run(name, func(t *testing.T) {
			mapped := MapError(orig)
			if exitcode.FromError(mapped) != exitcode.AuthRequired || !strings.Contains(mapped.Error(), MCPOnlyRemedy) {
				t.Fatalf("want exit 3 with the remedy, got %d: %q", exitcode.FromError(mapped), mapped.Error())
			}
			if len(graphQLErrors(mapped)) != 1 {
				t.Error("the GraphQL envelope must stay reachable through the wrapped chain")
			}
			if !IsMCPOnlyCredential(mapped) {
				t.Error("IsMCPOnlyCredential must still recognise the refusal after MapError")
			}
			if !strings.HasPrefix(mapped.Error(), "This OAuth credential is limited to the MCP surface.") {
				t.Errorf("the rendered message must open with the server's sentence, not Apollo's prefix: %q", mapped.Error())
			}
		})
	}
}

// Several errors in one response: Apollo's prefix is removed from EACH before
// they are joined, not only from the front of the joined string (PR #690
// review, @copilot).
func TestMapErrorMCPOnlyStripsTheApolloPrefixFromEveryMessage(t *testing.T) {
	two := gqlerror.List{
		{Message: "Context creation failed: This OAuth credential is limited to the MCP surface.", Extensions: map[string]any{"code": "FORBIDDEN"}},
		{Message: "Context creation failed: something else was refused too.", Extensions: map[string]any{"code": "FORBIDDEN"}},
	}
	got := MapError(&graphql.HTTPError{StatusCode: 500, Response: graphql.Response{Errors: two}}).Error()
	if strings.Contains(got, "Context creation failed") {
		t.Errorf("a prefix survived the join: %q", got)
	}
	for _, want := range []string{"This OAuth credential is limited to the MCP surface.", "something else was refused too.", MCPOnlyRemedy} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q: %q", want, got)
		}
	}
}

// server#1220 types the shared memory-write gate. Its ordinary denial is the
// wire shape pinned by server#1308, and it must never read as a credential
// refusal, before the fix or after. The message is the LIVE one, not a
// paraphrase. Only the code changes: an untyped code today (exit 1),
// FORBIDDEN with no reason once typed (exit 8, "ask for access"). A future
// non-OAuth reason on the same denial also stays exit 8. Exit 3 is reserved
// for OAUTH_SCOPE_INSUFFICIENT/UNSUPPORTED, which a different credential
// fixes.
func TestMemoryWriteDenialIsNotAScopeRefusal(t *testing.T) {
	const live = "Forbidden: no write access to this memory"
	for _, c := range []struct {
		name string
		ext  map[string]any
		want int
	}{
		{"before #1220: untyped", map[string]any{"code": "UNTYPED_SERVER_ERROR"}, exitcode.Error},
		{"after #1220: typed, no reason", map[string]any{"code": "FORBIDDEN"}, exitcode.Forbidden},
		{"typed, a non-OAuth reason", map[string]any{"code": "FORBIDDEN", "reason": "MEMORY_WRITE_DENIED"}, exitcode.Forbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := gqlerror.List{{Message: live, Path: ast.Path{ast.PathName("createEdge")}, Extensions: c.ext}}
			if got := OAuthScopeRefusal(err); got != "" {
				t.Fatalf("an ordinary write denial classified as scope refusal %q", got)
			}
			mapped := MapError(err)
			if got := exitcode.FromError(mapped); got != c.want {
				t.Errorf("exit = %d, want %d: %v", got, c.want, mapped)
			}
			if strings.Contains(mapped.Error(), MCPOnlyRemedy) || strings.Contains(mapped.Error(), UnsupportedScopeRemedy) {
				t.Errorf("an ordinary denial must not carry a credential remedy: %v", mapped)
			}
			if !strings.Contains(mapped.Error(), live) {
				t.Errorf("the server's sentence must survive mapping: %v", mapped)
			}
		})
	}
}

// server#1306: extensions.reason decides when present; the prose is only the
// fallback for servers that predate it.
func TestOAuthScopeRefusalPrefersReason(t *testing.T) {
	forbidden := func(msg string, ext map[string]any) error {
		e := map[string]any{"code": "FORBIDDEN"}
		for k, v := range ext {
			e[k] = v
		}
		return gqlerror.List{{Message: msg, Extensions: e}}
	}
	unsupported := "This OAuth credential carries a scope this server does not support (telepathy), so it is refused everywhere. Sign in again to get a credential with supported scopes."
	for _, c := range []struct {
		name string
		err  error
		want ScopeRefusal
	}{
		{"reason INSUFFICIENT, reworded prose", forbidden("Some future wording.", map[string]any{"reason": "OAUTH_SCOPE_INSUFFICIENT"}), ScopeMCPOnly},
		{"reason UNSUPPORTED, its own sentence", forbidden(unsupported, map[string]any{"reason": "OAUTH_SCOPE_UNSUPPORTED"}), ScopeUnsupported},
		{"no reason, MCP-only prose (older server)", forbidden("Context creation failed: This OAuth credential is limited to the MCP surface.", nil), ScopeMCPOnly},
		{"unknown reason, no prose", forbidden("Nope.", map[string]any{"reason": "OAUTH_SCOPE_FUTURE"}), ""},
		// #698 review: a PRESENT reason decides, even with the legacy sentence.
		{"unknown reason, MCP-only prose", forbidden("This OAuth credential is limited to the MCP surface.", map[string]any{"reason": "OAUTH_SCOPE_FUTURE"}), ""},
		{"reason on a non-FORBIDDEN code", gqlerror.List{{Message: "x", Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR", "reason": "OAUTH_SCOPE_INSUFFICIENT"}}}, ""},
		{"ordinary FORBIDDEN", forbidden("You do not have access to this memory.", nil), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := OAuthScopeRefusal(c.err); got != c.want {
				t.Errorf("OAuthScopeRefusal = %q, want %q", got, c.want)
			}
			mapped := MapError(c.err)
			wantExit := exitcode.Forbidden
			if c.want != "" {
				wantExit = exitcode.AuthRequired
			} else if c.name == "reason on a non-FORBIDDEN code" {
				wantExit = exitcode.Error
			}
			if exitcode.FromError(mapped) != wantExit {
				t.Errorf("exit = %d, want %d: %v", exitcode.FromError(mapped), wantExit, mapped)
			}
			if c.want == ScopeUnsupported && (!strings.Contains(mapped.Error(), UnsupportedScopeRemedy) || strings.Contains(mapped.Error(), "MCP clients only")) {
				t.Errorf("an unsupported scope needs its own remedy, not the MCP-only one: %v", mapped)
			}
		})
	}
}

func TestUnknownChatReadSuppressionArgumentRequiresExactEnvelope(t *testing.T) {
	message := `Unknown argument "advanceReadState" on field "Query.teamChatMessages".`
	for _, tc := range []struct {
		name, message, code string
		want                bool
	}{
		{"exact", message, "GRAPHQL_VALIDATION_FAILED", true},
		{"uncoded validation", message, "", true},
		{"business", message, "FORBIDDEN", false},
		{"other field", strings.ReplaceAll(message, "teamChatMessages", "channelMessages"), "GRAPHQL_VALIDATION_FAILED", false},
		{"other argument", strings.ReplaceAll(message, "advanceReadState", "beforeSeq"), "GRAPHQL_VALIDATION_FAILED", false},
		{"mention only", `advanceReadState on Query.teamChatMessages failed`, "GRAPHQL_VALIDATION_FAILED", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &graphql.HTTPError{StatusCode: 400, Response: graphql.Response{Errors: gqlerror.List{{Message: tc.message, Extensions: map[string]any{"code": tc.code}}}}}
			if got := IsUnknownGraphQLArgument(err, "advanceReadState", "Query.teamChatMessages"); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
	mixed := gqlerror.List{{Message: message, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}, {Message: "denied", Extensions: map[string]any{"code": "FORBIDDEN"}}}
	if IsUnknownGraphQLArgument(mixed, "advanceReadState", "Query.teamChatMessages") {
		t.Fatal("mixed refusal retried")
	}
	if IsUnknownGraphQLArgument(errors.New(message), "advanceReadState", "Query.teamChatMessages") {
		t.Fatal("unparsed error retried")
	}
}

func TestInboxTypedRefusalCodes(t *testing.T) {
	for code, want := range map[string]int{"WAKE_PROOF_STALE": exitcode.Conflict, "WAKE_PROOF_INVALID": exitcode.Usage, "WAKE_PROOF_REQUESTER_MISMATCH": exitcode.Forbidden} {
		if got := exitcode.FromError(MapError(gqlErr(code))); got != want {
			t.Errorf("%s=%d want %d", code, got, want)
		}
	}
}

func TestIsGraphQLValidationOnlyFor(t *testing.T) {
	unknown := func(f string) *gqlerror.Error {
		return &gqlerror.Error{Message: `Cannot query field "` + f + `" on type "Worker".`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}
	}
	forbidden := &gqlerror.Error{Message: "not allowed", Extensions: map[string]any{"code": "FORBIDDEN"}}
	for _, tc := range []struct {
		name string
		errs gqlerror.List
		want bool
	}{
		{"one named field", gqlerror.List{unknown("a")}, true},
		{"both named fields", gqlerror.List{unknown("a"), unknown("b")}, true},
		{"named field plus FORBIDDEN", gqlerror.List{unknown("a"), forbidden}, false},
		{"FORBIDDEN first", gqlerror.List{forbidden, unknown("b")}, false},
		{"named plus another unknown field", gqlerror.List{unknown("a"), unknown("c")}, false},
		{"no errors", gqlerror.List{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &graphql.HTTPError{StatusCode: 400, Response: graphql.Response{Errors: tc.errs}}
			if got := IsGraphQLValidationOnlyFor(err, "a", "b"); got != tc.want {
				t.Errorf("= %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsFrameworkValidationOnlyFor(t *testing.T) {
	coded := func(f string) *gqlerror.Error {
		return &gqlerror.Error{Message: `Cannot query field "` + f + `" on type "Row".`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}
	}
	// genqlient's shape for a non-JSON non-200 body: one code-less error whose
	// message is the raw text.
	rawText := &gqlerror.Error{Message: `Cannot query field "a" on type "Row".`}
	for _, tc := range []struct {
		name string
		errs gqlerror.List
		want bool
	}{
		{"coded, one field", gqlerror.List{coded("a")}, true},
		{"coded, both fields", gqlerror.List{coded("a"), coded("b")}, true},
		{"raw text body naming the field", gqlerror.List{rawText}, false},
		{"coded plus raw text", gqlerror.List{coded("a"), rawText}, false},
		{"coded plus another field", gqlerror.List{coded("a"), coded("c")}, false},
		{"no errors", gqlerror.List{}, false},
		// cli#1957 LOCAL P2: the rejected field is "c"; "a" only appears in the
		// validator's suggestion, so the server has "a" and this is not our refusal.
		{"target only in a did-you-mean suggestion", gqlerror.List{{Message: `Cannot query field "c" on type "Row". Did you mean "a"?`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}}, false},
		{"target only as the type name", gqlerror.List{{Message: `Cannot query field "c" on type "a".`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}}, false},
		{"rejected field with a suggestion", gqlerror.List{{Message: `Cannot query field "a" on type "Row". Did you mean "b"?`, Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}}}, true},
		// An explicitly different code on a matching message is not the framework's.
		{"other code on a matching message", gqlerror.List{{Message: `Cannot query field "a" on type "Row".`, Extensions: map[string]any{"code": "BAD_USER_INPUT"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &graphql.HTTPError{StatusCode: 400, Response: graphql.Response{Errors: tc.errs}}
			if got := IsFrameworkValidationOnlyFor(err, "a", "b"); got != tc.want {
				t.Errorf("= %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBulkTemplateRefusalRoot1701(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"root", gqlErr("FORBIDDEN"), true},
		{"gateway refusal envelope", &graphql.HTTPError{StatusCode: 502, Response: graphql.Response{Errors: gqlerror.List{{Message: "forbidden", Extensions: map[string]any{"code": "FORBIDDEN"}}}}}, false},
		{"nested", gqlerror.List{{Message: "forbidden", Path: ast.Path{ast.PathName("applyMemoryConfigTemplateToMemories"), ast.PathName("results")}, Extensions: map[string]any{"code": "FORBIDDEN"}}}, false},
		{"mixed", gqlerror.List{{Message: "forbidden", Extensions: map[string]any{"code": "FORBIDDEN"}}, {Message: "fault", Extensions: map[string]any{"code": "INTERNAL_SERVER_ERROR"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := BulkTemplateApplyRefusedBeforeWrite(tc.err); got != tc.want {
				t.Fatalf("got%v want%v", got, tc.want)
			}
		})
	}
}

func TestOnlyErrorCodes(t *testing.T) {
	list := func(codes ...string) error {
		var l gqlerror.List
		for _, c := range codes {
			l = append(l, &gqlerror.Error{Message: c, Extensions: map[string]any{"code": c}})
		}
		return l
	}
	known := []string{"NODE_NOT_FOUND", "FORBIDDEN"}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"one known", list("FORBIDDEN"), true},
		{"all known", list("FORBIDDEN", "NODE_NOT_FOUND"), true},
		{"mixed", list("FORBIDDEN", "INTERNAL_SERVER_ERROR"), false},
		{"unknown only", list("INTERNAL_SERVER_ERROR"), false},
		{"no code", gqlerror.List{{Message: "x"}}, false},
		{"not graphql", errors.New("boom"), false},
		{"nil", nil, false},
		// cli#1907: a 5xx envelope is not proof of a refusal (a gateway can
		// answer 502 with an errors body after the server acted), so a known
		// code inside one is still false. A 4xx envelope reads as a refusal.
		{"502 envelope carrying a known code", &graphql.HTTPError{StatusCode: 502, Response: graphql.Response{Errors: list("FORBIDDEN").(gqlerror.List)}}, false},
		{"500 envelope carrying only known codes", &graphql.HTTPError{StatusCode: 500, Response: graphql.Response{Errors: list("FORBIDDEN", "NODE_NOT_FOUND").(gqlerror.List)}}, false},
		{"403 envelope carrying a known code", &graphql.HTTPError{StatusCode: 403, Response: graphql.Response{Errors: list("FORBIDDEN").(gqlerror.List)}}, true},
	}
	for _, tc := range cases {
		if got := OnlyErrorCodes(tc.err, known...); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// ErrorCodeExtension (the typed-error contract behind host_run's
// ALREADY_REPORTED read, #1474): the extension comes off the error CARRYING
// the code, not the first error in the list; a missing key, a non-string
// value, or no error with the code reads as absent — never a guess.
func TestErrorCodeExtension(t *testing.T) {
	withStatus := gqlerror.List{
		{Message: "first, unrelated", Extensions: map[string]any{"code": "OTHER_CODE"}},
		{Message: "already reported", Extensions: map[string]any{
			"code": "HOST_OPERATION_ALREADY_REPORTED", "status": "FAILED"}},
	}
	if v, ok := ErrorCodeExtension(error(withStatus), "HOST_OPERATION_ALREADY_REPORTED", "status"); !ok || v != "FAILED" {
		t.Fatalf("the extension is read off the error carrying the code: %q %v", v, ok)
	}
	absent := gqlerror.List{{Message: "already reported", Extensions: map[string]any{"code": "HOST_OPERATION_ALREADY_REPORTED"}}}
	if v, ok := ErrorCodeExtension(error(absent), "HOST_OPERATION_ALREADY_REPORTED", "status"); ok || v != "" {
		t.Fatalf("an absent extension reads as absent: %q %v", v, ok)
	}
	nonString := gqlerror.List{{Message: "already reported", Extensions: map[string]any{
		"code": "HOST_OPERATION_ALREADY_REPORTED", "status": 7}}}
	if v, ok := ErrorCodeExtension(error(nonString), "HOST_OPERATION_ALREADY_REPORTED", "status"); ok || v != "" {
		t.Fatalf("a non-string extension reads as absent: %q %v", v, ok)
	}
	mismatch := gqlerror.List{{Message: "boom", Extensions: map[string]any{"code": "SOME_OTHER_CODE", "status": "FAILED"}}}
	if v, ok := ErrorCodeExtension(error(mismatch), "HOST_OPERATION_ALREADY_REPORTED", "status"); ok || v != "" {
		t.Fatalf("an extension on a different code is not read: %q %v", v, ok)
	}
	if v, ok := ErrorCodeExtension(errors.New("not graphql"), "HOST_OPERATION_ALREADY_REPORTED", "status"); ok || v != "" {
		t.Fatalf("a non-GraphQL error reads as absent: %q %v", v, ok)
	}
	wrapped := fmt.Errorf("wrapped: %w", error(withStatus))
	if v, ok := ErrorCodeExtension(wrapped, "HOST_OPERATION_ALREADY_REPORTED", "status"); !ok || v != "FAILED" {
		t.Fatalf("a wrapped GraphQL error is still read: %q %v", v, ok)
	}
}

func TestErrorDetails(t *testing.T) {
	list := gqlerror.List{
		{Message: "a", Extensions: map[string]any{"code": "X"}},
		{Message: "b"},
	}
	want := []ErrorDetail{{Code: "X", Message: "a"}, {Code: "", Message: "b"}}
	for _, tc := range []struct {
		name string
		err  error
		want []ErrorDetail
	}{
		{"nil", nil, nil},
		{"transport failure", errors.New("dial tcp: refused"), nil},
		{"http error with a graphql body", &graphql.HTTPError{StatusCode: 400, Response: graphql.Response{Errors: list}}, want},
		{"http error with no graphql body", &graphql.HTTPError{StatusCode: 502}, nil},
		{"graphql list, no extensions on one", list, want},
		{"wrapped graphql list", fmt.Errorf("call: %w", list), want},
		{"single gqlerror", &gqlerror.Error{Message: "a", Extensions: map[string]any{"code": "X"}}, []ErrorDetail{{Code: "X", Message: "a"}}},
		{"extensions without a code", gqlerror.List{{Message: "c", Extensions: map[string]any{"other": 1}}}, []ErrorDetail{{Code: "", Message: "c"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ErrorDetails(tc.err)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("[%d] got %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// cli#3615 (cor:urn:010:02, hadron-server#5993): a complete URN ending in
// @<instance> names another Hadron server, which the server refuses with
// FEDERATION_NOT_SUPPORTED. It is a usage error like URN_NOT_QUALIFIED, the
// text is the CLI's own (whatever the server said), and the code stays on the
// error for --json.
func TestFederationNotSupportedIsAUsageErrorWithTheCLIsText3615(t *testing.T) {
	raw := gqlerror.List{{Message: "server wording that may change", Extensions: map[string]any{"code": "FEDERATION_NOT_SUPPORTED"}}}
	got := MapError(raw)
	if exitcode.FromError(got) != exitcode.Usage {
		t.Fatalf("exit %d, want %d: %v", exitcode.FromError(got), exitcode.Usage, got)
	}
	if got.Error() != FederatedRefsNotSupported {
		t.Fatalf("text %q, want the CLI's own %q", got.Error(), FederatedRefsNotSupported)
	}
	if !strings.Contains(FederatedRefsNotSupported, "not supported yet") || !strings.Contains(FederatedRefsNotSupported, "federated") {
		t.Fatalf("the text must say federated refs are not supported yet: %q", FederatedRefsNotSupported)
	}
	var coded interface{ ServerCode() string }
	if !errors.As(got, &coded) || coded.ServerCode() != "FEDERATION_NOT_SUPPORTED" {
		t.Fatalf("the server code must stay on the error: %#v", got)
	}
}
