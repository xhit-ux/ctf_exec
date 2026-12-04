//go:build integration

package rabbitmq

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/config"
	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

func TestRabbitMQReconnectsAndRedelivers(t *testing.T) {
	host, rawPort, err := net.SplitHostPort(os.Getenv("CTF_TEST_RABBITMQ"))
	if err != nil {
		t.Fatal("请为独立 RabbitMQ 设置 CTF_TEST_RABBITMQ")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	client, err := New(ctx, config.RabbitMQConfig{
		Host: host, Port: port, User: "ctf_test", Password: os.Getenv("CTF_TEST_MQ_PASSWORD"),
		VHost: "/", ReconnectDelay: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Shutdown()

	queue := "regression." + uuid.NewString()
	subscribe := func() (<-chan amqp.Delivery, *amqp.Channel) {
		t.Helper()
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			deliveries, channel, err := client.ConsumeTasks(ctx, queue, 1)
			if err == nil {
				return deliveries, channel
			}
			select {
			case <-ctx.Done():
				t.Fatal("重连后的任务订阅超时")
			case <-ticker.C:
			}
		}
	}
	receive := func(deliveries <-chan amqp.Delivery) amqp.Delivery {
		t.Helper()
		select {
		case delivery, ok := <-deliveries:
			if !ok {
				t.Fatal("消费在消息投递前结束")
			}
			var payload map[string]string
			if err := json.Unmarshal(delivery.Body, &payload); err != nil || payload["task_id"] != "reconnect-check" {
				t.Fatal("收到的任务消息不一致")
			}
			return delivery
		case <-ctx.Done():
			t.Fatal("等待 RabbitMQ 投递超时")
		}
		return amqp.Delivery{}
	}

	deliveries, channel := subscribe()
	if err := client.PublishTask(ctx, queue, map[string]string{"task_id": "reconnect-check"}); err != nil {
		t.Fatal(err)
	}
	last := receive(deliveries)
	for range 2 {
		client.connMu.RLock()
		connection := client.conn
		client.connMu.RUnlock()
		if err := connection.Close(); err != nil {
			t.Fatal(err)
		}
		_ = channel.Close()
		deliveries, channel = subscribe()
		last = receive(deliveries)
		if !last.Redelivered {
			t.Fatal("连接中断前未确认的任务未重新投递")
		}
	}
	// 重投确认后，队列保持为空。
	defer channel.Close()
	if err := last.Ack(false); err != nil {
		t.Fatal(err)
	}
	if _, err := channel.QueueDelete(queue, false, true, false); err != nil {
		t.Fatal(err)
	}
}
