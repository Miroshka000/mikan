//! What a server says of its networks, for the tests.

/// The bridge with a running addon on it, as Docker 29 prints it: the options of its version come
/// from the daemon, not from mikan.
pub const INSPECTED: &str = r#"{"Name":"mikan-addons-v3","Id":"6b1f0c3a9d5e47c28f04d1b7a2e9c6035d8f7a41b0c3e2d59687f4a1c0b3e2d5","Created":"2026-12-22T10:00:00.351226427Z","Scope":"local","Driver":"bridge","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":{},"Config":[{"Subnet":"172.30.0.0/24","Gateway":"172.30.0.1","AuxiliaryAddresses":{"dns-stub":"172.30.0.254"}}]},"Internal":true,"Attachable":false,"Ingress":false,"ConfigFrom":{"Network":""},"ConfigOnly":false,"Options":{"com.docker.network.bridge.enable_icc":"false","com.docker.network.bridge.enable_ip_masquerade":"false","com.docker.network.bridge.name":"mikan-addons-v3","com.docker.network.enable_ipv4":"true","com.docker.network.enable_ipv6":"false"},"Labels":{},"Containers":{"71e5392e84307a570c66cc0670964531c642b157cdce9239bd1a0cb5463fb17c":{"Name":"mikan-addon-crm","EndpointID":"1823ee7e66e55ce90e33cb463dc564dbd8af672f9e67bee3d269301a1042d772","MacAddress":"06:c1:49:7b:d1:db","IPv4Address":"172.30.0.2/24","IPv6Address":""}},"Status":{"IPAM":{"Subnets":{"172.30.0.0/24":{"IPsInUse":5,"DynamicIPsAvailable":251}}}}}"#;

/// The same bridge with nothing on it, as Docker 24 prints it.
pub const INSPECTED_BEFORE_28: &str = r#"{"Name":"mikan-addons-v3","Id":"6b1f0c3a9d5e47c28f04d1b7a2e9c6035d8f7a41b0c3e2d59687f4a1c0b3e2d5","Created":"2026-12-22T10:00:00.351226427Z","Scope":"local","Driver":"bridge","EnableIPv6":false,"IPAM":{"Driver":"default","Options":null,"Config":[{"Subnet":"172.30.0.0/24","IPRange":"","Gateway":"172.30.0.1","AuxiliaryAddresses":{"dns-stub":"172.30.0.254"}}]},"Internal":true,"Attachable":false,"Ingress":false,"ConfigFrom":{"Network":""},"ConfigOnly":false,"Containers":{},"Options":{"com.docker.network.bridge.enable_icc":"false","com.docker.network.bridge.enable_ip_masquerade":"false","com.docker.network.bridge.name":"mikan-addons-v3"},"Labels":{}}"#;

/// The rest of a server's networks: those every Docker has, a compose project's and a macvlan.
pub const OTHERS: &str = r#"{"Name":"bridge","Id":"0e0dbff40ff3fea6f6bec14a6b2e16df2d7744fe024f636659d2f5e504ee6405","Scope":"local","Driver":"bridge","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":null,"Config":[{"Subnet":"172.17.0.0/16","Gateway":"172.17.0.1"}]},"Internal":false,"Options":{"com.docker.network.bridge.default_bridge":"true","com.docker.network.bridge.enable_icc":"true","com.docker.network.bridge.enable_ip_masquerade":"true","com.docker.network.bridge.host_binding_ipv4":"0.0.0.0","com.docker.network.bridge.name":"docker0","com.docker.network.driver.mtu":"1500"},"Labels":{},"Containers":{}}
{"Name":"host","Id":"47ff8a95b577a628a008ea3acb2f55d35fbb5d8107200d79f0bd4dd83ef27b17","Scope":"local","Driver":"host","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":null,"Config":null},"Internal":false,"Options":{},"Labels":{},"Containers":{"77d77540095b85bae9a8c28d55d7a4e114e7f07aeb6fdfd485af936d553a9976":{"Name":"mikan-panel-1","EndpointID":"984e16611e685eea7515e7716c0b327310aaed4971985251138a23517667e181","MacAddress":"","IPv4Address":"","IPv6Address":""}},"Status":{"IPAM":{}}}
{"Name":"none","Id":"08e946e5bbb23d8e0114b237a1df143d82c87699188332e492b0b018791ed9fb","Scope":"local","Driver":"null","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":null,"Config":null},"Internal":false,"Options":{},"Labels":{},"Containers":{}}
{"Name":"shop_default","Id":"efef050479dba080e09f4f65bc2521115ac9767bcdfeab8b70a636553960970b","Scope":"local","Driver":"bridge","EnableIPv4":true,"EnableIPv6":true,"IPAM":{"Driver":"default","Options":null,"Config":[{"Subnet":"172.19.0.0/16","Gateway":"172.19.0.1"},{"Subnet":"fd4d:1::/64","Gateway":"fd4d:1::1"}]},"Internal":false,"Options":{"com.docker.network.enable_ipv4":"true","com.docker.network.enable_ipv6":"true"},"Labels":{"com.docker.compose.project":"shop"},"Containers":{}}
{"Name":"lan","Id":"44174f6ca90d664c0990038edbbcbeb73220e3f8be289c483b1151a39b174de3","Scope":"local","Driver":"macvlan","EnableIPv4":true,"EnableIPv6":false,"IPAM":{"Driver":"default","Options":{},"Config":[{"Subnet":"192.168.1.0/24","IPRange":"192.168.1.192/27","Gateway":"192.168.1.1"}]},"Internal":false,"Options":{"parent":"eth0"},"Labels":{},"Containers":{}}
"#;

/// `ip -4 route show table all` of a server with a hoster's private network, Docker and the bridge.
pub const ROUTES: &str = "default via 203.0.113.1 dev eth0 proto static metric 100
10.20.0.0/16 via 10.20.0.1 dev enp7s0 proto static
10.20.0.1 dev enp7s0 scope link
172.17.0.0/16 dev docker0 proto kernel scope link src 172.17.0.1 linkdown
172.19.0.0/16 dev br-efef050479db proto kernel scope link src 172.19.0.1
172.30.0.0/24 dev mikan-addons-v3 proto kernel scope link src 172.30.0.1
203.0.113.0/24 dev eth0 proto kernel scope link src 203.0.113.7
local 10.20.0.7 dev enp7s0 table local proto kernel scope host src 10.20.0.7
broadcast 10.20.0.255 dev enp7s0 table local proto kernel scope link src 10.20.0.7
local 127.0.0.0/8 dev lo table local proto kernel scope host src 127.0.0.1
local 127.0.0.1 dev lo table local proto kernel scope host src 127.0.0.1
broadcast 127.255.255.255 dev lo table local proto kernel scope link src 127.0.0.1
local 172.30.0.1 dev mikan-addons-v3 table local proto kernel scope host src 172.30.0.1
broadcast 172.30.0.255 dev mikan-addons-v3 table local proto kernel scope link src 172.30.0.1
";
