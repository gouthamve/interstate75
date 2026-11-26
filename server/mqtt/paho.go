package mqtt

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/gouthamve/interstate75/server/config"
)

const (
	timeout = 5 * time.Second
	// How long to leave a broker that refused or did not answer.
	retry = 10 * time.Second
)

// broker is a client that connects with paho.
type broker struct {
	url  string
	conn paho.Client

	mu      sync.Mutex
	begun   bool // connected once; paho reconnects by itself from then on
	tried   time.Time
	problem string
}

func dial(cfg config.MQTT, fresh func(), receive func(topic string, payload []byte)) client {
	b := &broker{url: cfg.URL}
	suffix := make([]byte, 4)
	rand.Read(suffix)
	opts := paho.NewClientOptions().
		AddBroker(cfg.URL).
		SetClientID("i75d-"+hex.EncodeToString(suffix)).
		SetUsername(cfg.Username).
		SetPassword(cfg.Password).
		SetWill(status, "offline", 1, true).
		SetConnectTimeout(timeout).
		SetAutoReconnect(true).
		SetMaxReconnectInterval(retry).
		SetOnConnectHandler(func(c paho.Client) {
			log.Printf("mqtt: connected to %s", cfg.URL)
			// Subscriptions do not outlive a connection.
			c.Subscribe(base+"/+/+/set", 1, func(_ paho.Client, m paho.Message) {
				// Not on paho's own goroutine, which the reply needs.
				go receive(m.Topic(), m.Payload())
			})
			b.note("")
			fresh()
		}).
		SetConnectionLostHandler(func(_ paho.Client, err error) {
			log.Printf("mqtt: connection lost: %v", err)
			b.note(fmt.Sprintf("connection to %s lost: %v", cfg.URL, err))
		})
	b.conn = paho.NewClient(opts)
	return b
}

func (b *broker) note(problem string) {
	b.mu.Lock()
	b.problem = problem
	b.mu.Unlock()
}

func (b *broker) Problem() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.problem
}

func (b *broker) Connected() bool {
	if b.conn.IsConnectionOpen() {
		return true
	}
	b.mu.Lock()
	wait := b.begun || time.Since(b.tried) < retry
	if !wait {
		b.tried = time.Now()
	}
	b.mu.Unlock()
	if wait {
		return false
	}
	token := b.conn.Connect()
	err := fmt.Errorf("no answer")
	if token.WaitTimeout(2 * timeout) {
		err = token.Error()
	}
	if err != nil {
		log.Printf("mqtt: %s: %v", b.url, err)
		b.note(fmt.Sprintf("%s: %v", b.url, err))
		return false
	}
	b.mu.Lock()
	b.begun = true
	b.mu.Unlock()
	return true
}

func (b *broker) Publish(topic string, payload []byte) error {
	token := b.conn.Publish(topic, 1, true, payload)
	if !token.WaitTimeout(timeout) {
		return fmt.Errorf("no answer from the broker")
	}
	return token.Error()
}

func (b *broker) Close() {
	if b.conn.IsConnectionOpen() {
		b.Publish(status, []byte("offline"))
	}
	b.conn.Disconnect(250)
}
