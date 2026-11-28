package update

import "context"

// PrepareQuit 拒绝新的下载或安装，取消进行中的下载，并等待更新清理或安装事务结束。
// 调用方取消退出时调用返回的恢复函数。
func (c *Checker) PrepareQuit(ctx context.Context) (resume func(), err error) {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return nil, ErrUpdateInProgress
	}
	c.closing = true
	done := c.updateDone
	c.cancelDownloadLocked()
	c.mu.Unlock()

	resume = func() {
		c.mu.Lock()
		c.closing = false
		c.mu.Unlock()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			resume()
			return nil, ctx.Err()
		}
	}
	return resume, nil
}
