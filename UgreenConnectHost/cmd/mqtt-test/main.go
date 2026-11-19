package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

func main() {
	broker := "tls://112.74.102.10:8883"
	username := "44e2457f1922d118345d93e45854ce94"
	password := "44e2457f1922d118345d93e45854ce94"
	deviceID := flag.String("device-id", "", "authenticated UgreenConnect device serial")
	flag.Parse()
	if strings.TrimSpace(*deviceID) == "" {
		fmt.Fprintln(os.Stderr, "-device-id is required")
		os.Exit(2)
	}
	identity, err := mqttgateway.BuildMQTTIdentity(*deviceID, mqttgateway.RouteSnapshot{
		Topic:     "jsEc",
		TopicType: "js",
		ExitTopic: "jsExit",
		Slot:      1,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid device identity: %v\n", err)
		os.Exit(2)
	}
	clientID := identity.ClientID

	fmt.Println("====================================")
	fmt.Println("MQTT Broker 手动连接测试")
	fmt.Println("====================================")
	fmt.Printf("Broker:    %s\n", broker)
	fmt.Printf("Username:  %s\n", username)
	fmt.Printf("ClientID:  %s\n", clientID)
	fmt.Println("------------------------------------")

	opts := mqtt.NewClientOptions().
		AddBroker(broker).
		SetUsername(username).
		SetPassword(password).
		SetClientID(clientID).
		SetAutoReconnect(false).
		SetCleanSession(true).
		SetConnectRetry(false).
		SetConnectTimeout(15 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetPingTimeout(10 * time.Second).
		SetTLSConfig(&tls.Config{
			InsecureSkipVerify: true,
		})

	opts.OnConnect = func(c mqtt.Client) {
		fmt.Println("\n✅✅✅ 成功连接到 MQTT Broker！")
		fmt.Printf("   时间: %s\n", time.Now().Format(time.RFC3339))

		topic := identity.LocalDeviceTopic
		token := c.Subscribe(topic, 0, nil)
		token.Wait()
		if token.Error() != nil {
			fmt.Printf("   ⚠️ 订阅失败: %v\n", token.Error())
		} else {
			fmt.Printf("   ✅ 已订阅主题: %s\n", topic)
		}

		fmt.Println("\n⏳ 保持连接 30 秒（等待消息）...")
		time.Sleep(30 * time.Second)
		c.Disconnect(1000)
		fmt.Println("   断开连接")
	}

	opts.OnConnectionLost = func(c mqtt.Client, err error) {
		fmt.Printf("\n❌❌❌ 连接丢失！\n")
		fmt.Printf("   错误: %v\n", err)
		fmt.Printf("   时间: %s\n", time.Now().Format(time.RFC3339))
		os.Exit(1)
	}

	opts.OnReconnecting = func(c mqtt.Client, opts *mqtt.ClientOptions) {
		fmt.Println("🔄 正在重连...")
	}

	client := mqtt.NewClient(opts)

	fmt.Println("\n⏳ 正在连接到 MQTT Broker (超时 15 秒)...")
	connectToken := client.Connect()
	connectToken.Wait()

	if connectToken.Error() != nil {
		fmt.Printf("\n❌❌❌ 连接失败！\n")
		fmt.Printf("   错误: %v\n", connectToken.Error())
		fmt.Printf("   时间: %s\n", time.Now().Format(time.RFC3339))
		os.Exit(1)
	}

	select {}
}
