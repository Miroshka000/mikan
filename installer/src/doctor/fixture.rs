//! What a sound panel's server with addons v3 says of itself, for the tests.

/// `nft -s -t list ruleset`: Docker's rules, ufw's with the doors of the bridge, and the tables of
/// addons v3.
pub const RULESET: &str = r#"table ip raw {
	chain PREROUTING {
		type filter hook prerouting priority raw; policy accept;
		ip daddr 172.19.0.2 iifname != "br-efef050479db" counter drop
		ip daddr 172.30.0.2 iifname != "mikan-addons-v3" counter drop
	}
}
# Warning: table ip nat is managed by iptables-nft, do not touch!
table ip nat {
	chain DOCKER {
		iifname != "br-efef050479db" tcp dport 8080 counter dnat to 172.19.0.2:80
	}

	chain PREROUTING {
		type nat hook prerouting priority dstnat; policy accept;
		fib daddr type local counter jump DOCKER
	}

	chain POSTROUTING {
		type nat hook postrouting priority srcnat; policy accept;
		ip saddr 172.19.0.0/16 oifname != "br-efef050479db" counter masquerade
	}
}
# Warning: table ip filter is managed by iptables-nft, do not touch!
table ip filter {
	chain DOCKER-BRIDGE {
		oifname "br-efef050479db" counter jump DOCKER
	}

	chain DOCKER-FORWARD {
		counter jump DOCKER-INTERNAL
		counter jump DOCKER-BRIDGE
		iifname "br-efef050479db" counter accept
	}

	chain DOCKER-INTERNAL {
		ip daddr != 172.30.0.0/24 iifname "mikan-addons-v3" counter drop
		ip saddr != 172.30.0.0/24 oifname "mikan-addons-v3" counter drop
	}

	chain DOCKER-USER {
	}

	chain FORWARD {
		type filter hook forward priority filter; policy drop;
		counter jump DOCKER-USER
		counter jump DOCKER-FORWARD
		counter jump ufw-before-forward
	}

	chain INPUT {
		type filter hook input priority filter; policy drop;
		counter jump ufw-user-input
	}

	chain ufw-before-forward {
		ct state related,established counter accept
		counter jump ufw-user-forward
	}

	chain ufw-user-forward {
	}

	chain ufw-user-input {
		iifname "mikan-addons-v3" ip daddr 172.30.0.1 tcp dport 41990 counter accept
		iifname "mikan-addons-v3" ip daddr 172.30.0.1 tcp dport 41991 counter accept
	}
}
table inet mikan_addons {
	chain prerouting {
		type filter hook prerouting priority raw; policy accept;
		iifname != "mikan-addons-v3" ip saddr 172.30.0.0/24 drop
	}

	chain input {
		type filter hook input priority filter - 10; policy accept;
		iifname "mikan-addons-v3" ct state established,related accept
		iifname "mikan-addons-v3" ip daddr 172.30.0.1 tcp dport { 41990, 41991 } ct state new accept
		iifname "mikan-addons-v3" reject
	}

	chain forward {
		type filter hook forward priority filter - 10; policy accept;
		iifname "mikan-addons-v3" reject
		oifname "mikan-addons-v3" drop
	}
}
table bridge mikan_addons {
	chain forward {
		type filter hook forward priority filter; policy accept;
		meta ibrname "mikan-addons-v3" drop
	}
}
table inet mikan_addons_stop {
	set stopped {
		type ipv4_addr
	}

	chain input {
		type filter hook input priority filter - 20; policy accept;
		ip saddr @stopped drop
	}
}
table inet mikan_egress {
	chain output {
		type filter hook output priority filter; policy accept;
		meta skuid 65533 ct state new ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 } reject
	}
}
"#;
