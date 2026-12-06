package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"unicode/utf8"
)

var errInvalidArguments = errors.New("invalid tool arguments")

type ToolClass string

const (
	ToolCompletePlanning                = "complete_planning"
	ToolPublishPlanCheckpoint           = "publish_plan_checkpoint"
	ReadTool                  ToolClass = "READ"
	MutationTool              ToolClass = "MUTATION"
)

const (
	ServerName                     = "omnigrex"
	ToolGetCollaborationRecord     = "get_collaboration_record"
	ToolGetIssue                   = "get_issue"
	ToolListIssueComments          = "list_issue_comments"
	ToolGetPullRequest             = "get_pull_request"
	ToolListPullRequestReviews     = "list_pull_request_reviews"
	ToolListReviewThreads          = "list_review_threads"
	ToolGetCheckRuns               = "get_check_runs"
	ToolGetHandoff                 = "get_handoff"
	ToolGetCheckRunDiagnostics     = "get_check_run_diagnostics"
	ToolListCIRuns                 = "list_ci_runs"
	ToolGetCIRun                   = "get_ci_run"
	ToolGetCIJobLogs               = "get_ci_job_logs"
	ToolSearchCIJobLogs            = "search_ci_job_logs"
	ToolRefreshDefaultBranch       = "refresh_default_branch"
	ToolPublishChanges             = "publish_changes"
	ToolOpenPR                     = "open_pr"
	ToolRequestReview              = "request_review"
	ToolSubmitReview               = "submit_review"
	ToolCommentOnIssue             = "comment_on_issue"
	ToolCommentOnPullRequest       = "comment_on_pull_request"
	ToolRequestClarification       = "request_clarification"
	ToolAssessHumanInput           = "assess_human_input"
	ToolResolveClarification       = "resolve_clarification"
	ToolReportBlocked              = "report_blocked"
	ToolConfirmPriorTerminalIntent = "confirm_prior_terminal_intent"
)

type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Class       ToolClass      `json:"-"`
}

func EmptyObjectSchema() map[string]any {
	return ObjectSchema(map[string]any{})
}

func ObjectSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) != 0 {
		schema["required"] = required
	}
	return schema
}

func StringSchema(minimum, maximum int) map[string]any {
	return map[string]any{"type": "string", "minLength": minimum, "maxLength": maximum}
}

func OperationIDSchema() map[string]any {
	return map[string]any{
		"type": "string", "minLength": 1, "maxLength": 128,
		"pattern": `^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`,
	}
}

func IntegerSchema(minimum, maximum int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum}
}

// ValidateArguments validates tool arguments against a tool input schema.
func ValidateArguments(raw json.RawMessage, schema map[string]any) error {
	if len(raw) == 0 {
		return errInvalidArguments
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errInvalidArguments
	}
	return validateSchemaValue(value, schema)
}

func validateSchemaValue(value any, schema map[string]any) error {
	switch schema["type"] {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return errInvalidArguments
		}
		properties, _ := schema["properties"].(map[string]any)
		for _, required := range stringValues(schema["required"]) {
			if _, present := object[required]; !present {
				return errInvalidArguments
			}
		}
		for name, propertyValue := range object {
			propertySchema, present := properties[name]
			if !present {
				return errInvalidArguments
			}
			typed, ok := propertySchema.(map[string]any)
			if !ok || validateSchemaValue(propertyValue, typed) != nil {
				return errInvalidArguments
			}
		}
	case "string":
		text, ok := value.(string)
		if !ok || utf8.RuneCountInString(text) < intValue(schema["minLength"]) || (intValue(schema["maxLength"]) > 0 && utf8.RuneCountInString(text) > intValue(schema["maxLength"])) {
			return errInvalidArguments
		}
		if values := stringValues(schema["enum"]); len(values) != 0 && !slices.Contains(values, text) {
			return errInvalidArguments
		}
	case "integer":
		number, ok := value.(json.Number)
		integer, err := number.Int64()
		if !ok || err != nil || integer < int64(intValue(schema["minimum"])) || integer > int64(intValue(schema["maximum"])) {
			return errInvalidArguments
		}
	case "array":
		items, ok := value.([]any)
		if !ok || len(items) < intValue(schema["minItems"]) || (intValue(schema["maxItems"]) > 0 && len(items) > intValue(schema["maxItems"])) {
			return errInvalidArguments
		}
		itemSchema, ok := schema["items"].(map[string]any)
		if !ok {
			return errInvalidArguments
		}
		for _, item := range items {
			if validateSchemaValue(item, itemSchema) != nil {
				return errInvalidArguments
			}
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return errInvalidArguments
		}
	default:
		return errInvalidArguments
	}
	return nil
}

func stringValues(value any) []string {
	switch values := value.(type) {
	case []string:
		return values
	case []any:
		result := make([]string, 0, len(values))
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return nil
			}
			result = append(result, text)
		}
		return result
	default:
		return nil
	}
}

func intValue(value any) int {
	switch number := value.(type) {
	case int:
		return number
	case float64:
		if number >= 0 && number <= math.MaxInt && math.Trunc(number) == number {
			return int(number)
		}
	case json.Number:
		parsed, err := number.Int64()
		if err == nil && parsed >= 0 && parsed <= math.MaxInt {
			return int(parsed)
		}
	}
	return 0
}
