package collie

import (
	"fmt"
)

func (sp *Super) answerApproval(req TaskRequest, by, answer string) error {
	_, err := sp.ledger.ResolveTaskRequest("picked/"+req.RequestID, requestDecision(req, by, answer))
	if err != nil {
		return fmt.Errorf("record approval answer: %w", err)
	}
	return nil
}
