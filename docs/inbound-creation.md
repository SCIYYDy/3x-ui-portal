# 入站创建与节点分发对照

上游版本为 3x-ui v3.13.0。[官方发行记录](https://github.com/MHSanaei/3x-ui/releases/tag/v3.13.0)

## 创建

协议枚举、面板实际渲染的选择项、条件谓词及入站 API 相互核对。TUN 在 Go 模型的 `oneof` 和前端选项中均存在。通用 TLS 谓词提到的 `http` 传输没有进入入站下拉框。HTTP 入站协议另计。OpenVPN 是此版本新增的出站类型。[协议枚举](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/frontend/src/schemas/primitives/protocol.ts) · [创建表单](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/frontend/src/pages/inbounds/form/InboundFormModal.tsx) · [条件谓词](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/frontend/src/lib/xray/protocol-capabilities.ts)

| 可创建协议 | 传输和安全 | 关键配置 |
| --- | --- | --- |
| VLESS | TCP、gRPC、XHTTP 可选 none/TLS/REALITY，WS、HTTPUpgrade 可选 none/TLS，mKCP、XDRIVE 仅 none | decryption/encryption，XDRIVE 必须提供 VLESS 加密及相应存储配置 |
| VMess、Trojan | 同 VLESS 的前六种传输 | 创建时 clients 为空。Trojan 可设置符合条件的 fallbacks |
| Shadowsocks | 六种通用传输。TCP、WS、gRPC、HTTPUpgrade、XHTTP 可选 TLS；mKCP 仅 none。只有 stream TCP 且 settings.network=tcp 才有 REALITY | method、password、settings.network、ivCheck。2022 AES 的 Base64 密钥按算法取 16 或 32 字节 |
| Hysteria | 固定 hysteria/TLS | settings.version=2、UDP 超时、按类型填 HTTP/3 伪装、QUIC TLS 证书与 h3 |
| MASQUE | 固定 masque/TLS | 地址前缀、masqueSettings.path、TLS 证书，默认 ALPN h3。上游也允许 h2 且无 h3 时改走 HTTP/2 |
| WireGuard | 原生隧道，可有 stream 选项，无可选 network、安全层 | 服务端 secretKey、网段、MTU、用户态或内核；空 peers 和 clients |
| Tunnel | 原生转发，可有 stream 选项，无可选 network、安全层 | rewriteAddress/rewritePort、portMap、allowedNetwork、followRedirect |
| HTTP、Mixed | 原生 HTTP 或 SOCKS/HTTP 代理 | accounts，Mixed 另有 auth、udp、ip |
| TUN | 原生接口 | 接口名、MTU、地址、DNS、路由 |
| MTProto | 独立服务 | fakeTlsDomain、客户端事后添加 |
| AmneziaWG | 独立隧道服务 | server 下的密钥对、网段、内核模式、混淆选项 |
| TUIC | 独立 QUIC 服务 | server.certificate、private_key（文件或 PEM）、ALPN、拥塞控制与 UDP 转发 |

完整组合由前后端共用的 [JSON 矩阵](../internal/server/inbound_combinations.json) 限定。高级设置允许填写面板支持的额外嵌套字段（如 inline PEM、Sockopt、FinalMask、XHTTP 分流）。`settings`、`streamSettings`、`sniffing` 在发送给上游的 JSON 中是字符串。原生无 stream 的协议传空串。MTProto、AmneziaWG、TUIC 的 sniffing 也传空串。上游列表兼容嵌套对象和历史字符串。VLESS / Trojan 在 TCP + TLS 或 REALITY 下可填 Xray 回落规则，VLESS 开启协议加密时须移除。面板独立管理的子入站绑定和 REALITY 目标监控另外有各自的 API。[序列化适配](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/frontend/src/lib/xray/inbound-form-adapter.ts) · [Go 模型](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/internal/database/model/model.go) · [新增和编辑 API](https://github.com/MHSanaei/3x-ui/blob/522ad1e4b1da642e3acb3c22af0e920b585ca5ce/internal/web/controller/inbound.go)
