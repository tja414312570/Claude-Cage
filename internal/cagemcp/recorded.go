package cagemcp

import (
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

// beginRecord writes the durable operation record of one MCP job, the same
// kind of record the Hub writes, so an MCP start, stop or delete shows up in
// the Hub's operations page and a Hub restart does not lose it. A record that
// cannot be written is not fatal: the job still runs, it just stays invisible.
func (s *Server) beginRecord(kind string, inst instances.Instance) func(error, string) {
	if s.Root == "" {
		return nil
	}
	_, finish, err := operations.NewRecorder(s.Root).Begin(kind, inst.ID, inst.Name, operations.OriginMCP)
	if err != nil {
		return nil
	}
	return finish
}

// endRecord closes a record opened by beginRecord.
func endRecord(finish func(error, string), runErr error, output string) {
	if finish != nil {
		finish(runErr, output)
	}
}
