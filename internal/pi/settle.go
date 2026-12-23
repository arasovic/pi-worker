package pi

import "context"

// WaitSettled blocks until the turn started by Prompt settles. agent_end is not
// the end, since retries, compaction and queued work can follow it.
func (c *rpcClient) WaitSettled(ctx context.Context) error {
	for !c.settled {
		frame, err := c.nextFrame(ctx)
		if isContextError(err) {
			// The caller stopped waiting but the turn is still running, so a
			// later wait must still see it settle.
			return err
		}
		if err != nil {
			return c.endTurn(frameError(err))
		}
		response, err := c.handleFrame(frame)
		if err == nil && response != nil {
			err = errUnexpectedResponse()
		}
		if err != nil {
			return c.endTurn(err)
		}
	}
	return c.endTurn(nil)
}

// endTurn stops expecting a settlement.
func (c *rpcClient) endTurn(err error) error {
	c.awaitingSettled = false
	return err
}

func errUnexpectedResponse() error {
	return newProtocolError("unexpected response while waiting for agent_settled")
}
