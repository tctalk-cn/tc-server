## 快速开始

本仓库已实现可用的直播推流链路（WHIP 推流 + WHEP 播放），详见 [docs/直播推流.md](docs/直播推流.md)。

```bash
go build -o bin/tc-server ./cmd/server && ./bin/tc-server -dev
# 推流页 http://127.0.0.1:7880/publish.html
# 播放页 http://127.0.0.1:7880/play.html
# ffmpeg 推流
ffmpeg -re -i input.mp4 -c:v libx264 -preset veryfast -tune zerolatency -pix_fmt yuv420p -g 50 \
  -f whip "http://127.0.0.1:7880/whip/publish?room=demo&identity=ffmpeg"
```

以下为音视频基础概念速查。

## RED
音视频开发中的"RED":
它通常指的是一种压缩算法，即"Redundant Audio Data"（冗余音频数据）。RED是一种用于音频数据传输的编码方案，旨在减少网络传输中的数据量和带宽需求。
RED算法通过在音频数据中引入冗余信息来提高传输的可靠性。它使用冗余音频数据来补偿在网络传输过程中可能丢失的音频数据包，以确保接收端能够正确还原音频信号。这种冗余数据可以是重复的音频数据，或者是根据先前接收到的音频数据进行预测生成的补偿数据。
RED编码在音频通信和流媒体应用中被广泛使用，以提供更好的音频传输质量和鲁棒性。它可以帮助减少音频丢失和抖动，提供更好的用户体验。

## TWCC
WebSocket TWCC (Transport-Wide Congestion Control) 是一种用于拥塞控制的机制，特别用于实时通信中的 WebSocket 连接。
TWCC 是在传输层上实现的拥塞控制机制，旨在解决实时通信中的拥塞问题。它通过监测网络的拥塞状态和调整数据传输速率来确保实时通信的质量和可靠性。
TWCC 通过在 WebSocket 协议中引入新的扩展来实现。这些扩展包括 "transport-cc" 和 "twcc-extension"。它们允许客户端和服务器在 WebSocket 连接上进行拥塞控制相关的参数交换和协商。
TWCC 的工作原理如下：
客户端和服务器在 WebSocket 握手过程中协商支持 TWCC。
一旦建立了 WebSocket 连接并启用了 TWCC，客户端和服务器就可以交换拥塞控制相关的信息。
客户端和服务器通过发送 TWCC 报文来共享拥塞状态和控制信息。这些报文包含了拥塞窗口大小、传输速率等参数。
接收方根据收到的 TWCC 报文来调整数据传输速率和拥塞窗口大小，以适应当前的网络拥塞情况。
TWCC 还可以通过发送 Feedback 报文来提供有关网络拥塞情况的反馈信息，以帮助发送方进行更精确的拥塞控制。
TWCC 的引入可以改善实时通信中的拥塞控制，提高传输的可靠性和质量。它适用于需要实时传输的应用，如视频会议、实时游戏等。
需要注意的是，TWCC 是一种可选的扩展机制，它需要客户端和服务器的支持和协商才能生效。不是所有的 WebSocket 实现都支持 TWCC，因此在使用 TWCC 时需要确保所使用的 WebSocket 库或框架支持该扩展。

## NACK
RTCP NACK 是 Real-time Transport Control Protocol (RTCP) 中的一种机制，用于处理丢包情况。当接收方在实时传输过程中检测到数据包丢失时，它可以通过发送 NACK 报文来请求发送方重新发送丢失的数据包。发送方收到 NACK 报文后，可以根据报文中指示的丢失数据包的序列号进行重传。
NACK 报文可以用于纠正传输中的丢包问题，提高实时通信的质量和可靠性。它通常与实时传输协议（如RTP）一起使用

## PLI
PLI (Picture Loss Indication) 是一种特殊的RTCP报文，用于视频通信中指示丢失图像的情况。当接收方检测到图像丢失或损坏时，它可以发送 PLI 报文给发送方。发送方接收到 PLI 报文后，会知道接收方需要重新发送该图像，以确保接收方能够正确显示连续的视频帧。
PLI 主要用于视频通信中，特别是基于实时传输协议（RTP）的视频传输。它帮助保持视频通信的连续性和质量，当接收方发现图像质量下降时，可以通过发送 PLI 报文来请求发送方重新发送丢失的图像。

## SDES
SDES 是 Secure Real-time Transport Protocol (SRTP) 的一部分，它代表 "Session Description Protocol (SDP) Security Descriptions"。SDES 用于在实时通信中提供媒体流的安全保护。

## SDP
SDP（Session Description Protocol）是一种用于描述多媒体会话的协议。它用于在实时通信中传输音频、视频和其他媒体流的相关信息，如编解码器类型、媒体格式、网络地址等。SDP通常与其他协议（如SIP、WebRTC等）结合使用，用于建立和管理实时通信会话。

## ICE
ICE（Interactive Connectivity Establishment）是一种用于在网络中建立对等连接的技术。
ICE 用于在网络中建立对等连接，允许两个终端设备直接通信，而无需通过中间服务器。
ICE 服务器充当中继点，帮助设备发现彼此并建立连接。ICE 服务器通常使用 STUN（Session Traversal Utilities for NAT）和 TURN（Traversal Using Relays around NAT）协议来实现。
STUN 用于设备之间的直接通信，而 TURN 则用于在设备之间无法直接通信时，通过中继服务器进行通信。ICE 服务器的作用是协助设备在不同网络环境下建立连接，以确保实时通信的可靠性和稳定性。

## Pacer
WebSocket Pacer 的主要目的是控制发送端的数据发送速率，以便与接收端的处理能力相匹配。它可以根据网络条件和接收端的反馈信息来动态地调整数据传输速率，以确保稳定的数据传输和良好的用户体验。
WebSocket Pacer 可以通过以下方式实现：
发送速率限制：WebSocket Pacer 可以设置发送速率的上限，以确保数据发送的速度不会超过接收端的处理能力。这可以通过设置发送数据的间隔时间或限制每个时间段内发送的数据量来实现。
拥塞控制：当网络拥塞或延迟增加时，WebSocket Pacer 可以根据接收端的反馈信息进行拥塞控制。它可以动态地调整发送速率，以避免数据丢失和网络拥塞的发生。
缓冲管理：WebSocket Pacer 还可以管理发送端的数据缓冲区，以平衡发送和接收之间的速度差异。它可以根据接收端的处理能力和网络状况来控制数据的缓冲和发送，以确保数据的平稳传输。

## NAL
"NAL"是H.264视频编码中的术语，表示网络抽象层单元（Network Abstraction Layer Unit）。H.264是一种常用的视频编码标准，它将视频数据分割为一系列的NAL单元进行传输。
NAL单元的类型由NAL单元头（NAL Unit Header）中的字段进行标识。

NAL单元类型（NalUnitType）是一个8位的字段，用于表示NAL单元的类型。根据H.264标准，NAL单元类型可以分为以下几种常见的类型：
非IDR图像的编码片段（Non-IDR slice）：表示一个非关键帧的编码片段。
IDR图像的编码片段（IDR slice）：表示一个关键帧的编码片段。
SEI（Supplemental Enhancement Information）：表示附加的增强信息，如时间戳、场景信息等。
SPS（Sequence Parameter Set）：表示序列参数集，包含了视频编码的参数信息。
PPS（Picture Parameter Set）：表示图像参数集，包含了图像的参数信息。
AUD（Access Unit Delimiter）：表示访问单元分隔符，用于标识不同的访问单元。

## ICE Lite
ICE Lite旨在在对等连接中的设备之间建立网络连接，特别是在NAT（网络地址转换）或防火墙等网络设备存在的情况下。ICE Lite通过使用STUN（Session Traversal Utilities for NAT）协议和一些简化的ICE机制来实现对等连接的建立。
ICE Lite相对于完整的ICE协议来说，减少了一些复杂的步骤和机制，以简化实现和减少开销。它主要用于具有较简单网络环境的设备，如移动设备和嵌入式系统，以提供对等连接的能力。
使用ICE Lite，设备可以通过STUN服务器获取自己的公共IP地址和端口，并通过交换候选地址信息来建立对等连接。ICE Lite不涉及复杂的中继和转发机制，因此在网络环境较为简单的情况下，可以更快地建立对等连接。

## SSRC
SSRC (Synchronization Source) 是 RTCP 中的一个重要概念，它代表一个同步源。在音频和视频会话中，每个参与者（例如发送者或接收者）都会被分配一个唯一的 SSRC 标识符。SSRC 用于标识数据包的来源，并在 RTCP 报文中用于识别和区分不同的参与者。
SSRC 的作用包括：
唯一标识参与者：每个参与者都被分配一个唯一的 SSRC 标识符，用于标识其发送的数据包。
数据包源标识：接收方可以通过 SSRC 来识别数据包的来源，以便正确处理和解码数据。
会话统计信息：SSRC 可以用于收集关于参与者的统计信息，例如数据包的发送速率、丢包率等。