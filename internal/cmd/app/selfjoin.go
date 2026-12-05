package app

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Khan/genqlient/graphql"
	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

type selfJoinDTO struct {
	State string  `json:"state"`
	Role  *string `json:"role"`
}
type selfJoinResult struct {
	SelfJoin *selfJoinDTO `json:"selfJoin"`
}

func readSelfJoin(ctx context.Context, client graphql.Client, ref string) (*selfJoinDTO, error) {
	resp, err := gen.GetAppSelfJoin(ctx, client, ref)
	if err != nil {
		if api.IsFrameworkValidationOnlyFor(err, "selfJoin") {
			metadata, lookupErr := gen.GetAppMetadata(ctx, client, ref)
			if lookupErr != nil {
				return nil, api.MapError(lookupErr)
			}
			if metadata == nil || metadata.App == nil {
				return nil, exitcode.Newf(exitcode.NotFound, "no App found (the App ref given is not shown)")
			}
			return nil, nil
		}
		return nil, api.MapError(err)
	}
	if resp == nil || resp.App == nil {
		return nil, exitcode.Newf(exitcode.NotFound, "no App found (the App ref given is not shown)")
	}
	if resp.App.SelfJoin == nil {
		return nil, nil
	}
	s := resp.App.SelfJoin
	return &selfJoinDTO{State: string(s.State), Role: s.Role}, nil
}

func selfJoinText(s *selfJoinDTO) string {
	if s == nil {
		return "not visible to you"
	}
	state := strings.ToLower(output.SafeCell(s.State))
	if s.Role != nil {
		return fmt.Sprintf("%s (role: %s)", state, output.SafeCell(*s.Role))
	}
	return state
}
func writeSelfJoin(w io.Writer, s *selfJoinDTO) error {
	_, err := fmt.Fprintf(w, "self-join: %s\n", selfJoinText(s))
	return err
}
