#!/usr/bin/env bats

load helpers

function setup() {
	setup_busybox
}

function teardown() {
	teardown_bundle
}

@test "runc create [second createRuntime hook fails]" {
	update_config '.hooks |= {"createRuntime": [{"path": "/bin/true"}, {"path": "/bin/false"}]}'

	run ! runc create --console-socket "$CONSOLE_SOCKET" test_hooks
	assert_output --partial "error running createRuntime hook #1:"
}

@test "runc create [hook fails]" {
	for hook in prestart createRuntime createContainer; do
		echo "testing hook $hook"
		update_config '.hooks |= {"'$hook'": [{"path": "/bin/true"}, {"path": "/bin/false"}]}'
		run ! runc create --console-socket "$CONSOLE_SOCKET" test_hooks
		assert_output --partial "error running $hook hook #1:"
	done
}

@test "runc run [hook fails]" {
	update_config '.process.args = ["/bin/echo", "Hello World"]'
	# All hooks except Poststop.
	for hook in prestart createRuntime createContainer startContainer poststart; do
		echo "testing hook $hook"
		update_config '.hooks |= {"'$hook'": [{"path": "/bin/true"}, {"path": "/bin/false"}]}'
		run ! runc run "test_hook-$hook"
		# Failed poststart hooks results in container being killed,
		# but only after it has started, so output may or may not appear.
		if [ "$hook" != "poststart" ]; then
			refute_output "Hello World"
		fi
		assert_output --partial "error running $hook hook #1:"
	done
}

# While runtime-spec does not say what environment variables hooks should have,
# if not explicitly specified, historically the StartContainer hook inherited
# the process environment specified for init.
#
# Check this behavior is preserved.
@test "runc run [startContainer hook should inherit process environment]" {
	cat >"rootfs/check-env.sh" <<-'EOF'
		#!/bin/sh -ue
		test $ONE = two
		test $FOO = bar
		echo $HOME # Test HOME is set w/o checking the value.
	EOF
	chmod +x "rootfs/check-env.sh"

	update_config '	  .process.args = ["/bin/true"]
			| .process.env = ["ONE=two", "FOO=bar"]
			| .hooks |= {"startContainer": [{"path": "/check-env.sh"}]}'
	run -0 runc run ct1
}

# https://github.com/opencontainers/runc/issues/1663
@test "runc run [hook's argv is preserved]" {
	# Check that argv[0] and argv[1] passed to the hook's binary
	# exactly as set in config.json.
	update_config '.hooks |= {"startContainer": [{"path": "/bin/busybox", "args": ["cat", "/nosuchfile"]}]}'
	run ! runc run ct1
	assert_output --regexp "cat: can't open.*/nosuchfile"

	# Busybox also accepts commands where argv[0] is "busybox",
	# and argv[1] is applet name. Test this as well.
	update_config '.hooks |= {"startContainer": [{"path": "/bin/busybox", "args": ["busybox", "cat", "/nosuchfile"]}]}'
	run ! runc run ct1
	assert_output --regexp "cat: can't open.*/nosuchfile"
}

@test "runc run [net sysctls are set before prestart and createRuntime hooks]" {
	requires root
	[ -d /proc/sys/net/ipv6 ] || skip "test requires IPv6"

	# A new network device gets its IPv6 settings from "default", so those of
	# the device added by the hook tell what "default" was at that time. The
	# sysctl of the device itself can only be set after the hook.
	# shellcheck disable=SC2016
	add_device='nsenter -n -t "$(jq .pid)" ip link add hook0 type dummy'
	update_config '	  .linux.sysctl |= {"net.ipv6.conf.default.accept_ra": "0", "net.ipv4.conf.hook0.rp_filter": "2"}
			| .process.args = ["grep", "-H", ".", "/proc/sys/net/ipv6/conf/hook0/accept_ra", "/proc/sys/net/ipv4/conf/hook0/rp_filter"]'

	for hook in prestart createRuntime; do
		echo "testing hook $hook"
		update_config --arg add_device "$add_device" '.hooks |= {"'$hook'": [{"path": "/bin/sh", "args": ["/bin/sh", "-c", $add_device]}]}'
		run -0 runc run "test_hook-$hook"
		assert_output --partial "/proc/sys/net/ipv6/conf/hook0/accept_ra:0"
		assert_output --partial "/proc/sys/net/ipv4/conf/hook0/rp_filter:2"
	done
}
