package notify

import (
	"sync"
	"testing"
	"time"
)

func TestTaskNotifierPublishAndUnsubscribe(t *testing.T) {
	notifier := &TaskNotifier{subscribers: make(map[string][]chan TaskStatusEvent)}
	event := TaskStatusEvent{UserID: "author", TaskID: "task-1", Status: "ready"}
	author := notifier.Subscribe(event.UserID)
	other := notifier.Subscribe("other")
	notifier.Publish(event)

	select {
	case got := <-author:
		if got != event {
			t.Fatalf("通知内容不一致，收到 %+v", got)
		}
	default:
		t.Fatal("任务所有者未收到通知")
	}
	select {
	case <-other:
		t.Fatal("其他用户收到任务通知")
	default:
	}
	notifier.Unsubscribe("other", other)
	// 保持该连接的缓冲区满载，验证它不会阻塞其他连接。
	for i := 0; i < cap(author); i++ {
		notifier.Publish(event)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for i := 0; i < 250; i++ {
			connection := notifier.Subscribe(event.UserID)
			start := make(chan struct{})
			var workers sync.WaitGroup
			workers.Add(2)
			go func() {
				defer workers.Done()
				<-start
				notifier.Publish(event)
			}()
			go func() {
				defer workers.Done()
				<-start
				notifier.Unsubscribe(event.UserID, connection)
			}()
			close(start)
			workers.Wait()
			for range connection {
			}
		}
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("并发发布或关闭订阅阻塞")
	}
	notifier.Unsubscribe(event.UserID, author)
	if len(notifier.subscribers) != 0 {
		t.Fatal("最后一个订阅关闭后仍有订阅记录")
	}
}
