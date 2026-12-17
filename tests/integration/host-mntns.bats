#!/usr/bin/env bats

load helpers

function setup() {
	requires root
	setup_busybox
	update_config '	  .linux.namespaces -= [{"type": "mount"}]
			| .linux.maskedPaths = []
			| .linux.readonlyPaths = []
			| .root.readonly = false'
}

function teardown() {
	# Remove the rootfs mount(s) left by a test (there can be more than
	# one, e.g. a mount made by a test, and a runc mount on top of it).
	while [ -v ROOT ] && mountpoint -q "$ROOT"/bundle/rootfs; do
		umount -R --lazy "$ROOT"/bundle/rootfs || break
	done
	teardown_bundle
}

# This test goes first, since without the fix, any test which runs
# a container in the host mount namespace changes the host mounts
# propagation, so the bug would go unnoticed.
@test "runc run [host mount ns] must not change host mounts propagation" {
	update_config '.process.args = ["true"]'

	# Check / and the mount the container bundle resides on.
	before=$(findmnt -n -o TARGET,PROPAGATION / && findmnt -n -o TARGET,PROPAGATION -T "$ROOT/bundle")
	run -0 runc run test_host_mntns
	after=$(findmnt -n -o TARGET,PROPAGATION / && findmnt -n -o TARGET,PROPAGATION -T "$ROOT/bundle")
	echo "before: $before"
	echo "after: $after"
	[ "$before" = "$after" ]
}

@test "runc run [host mount ns + hooks]" {
	update_config '	  .process.args = ["/bin/echo", "Hello World"]
			| .hooks |= . + {"createRuntime": [{"path": "/bin/sh", "args": ["/bin/sh", "-c", "touch createRuntimeHook.$$"]}]}'
	run -0 runc run test_host_mntns
	run -0 runc delete -f test_host_mntns

	# There should be one such file.
	run -0 ls createRuntimeHook.*
	[ "$(echo "$output" | wc -w)" -eq 1 ]
}

# https://github.com/opencontainers/runc/issues/2095
@test "runc delete [host mount ns] unmounts container mounts" {
	run -0 runc run -d --console-socket "$CONSOLE_SOCKET" test_host_mntns
	testcontainer test_host_mntns running

	# Container rootfs and its mounts are visible on the host.
	mountpoint -q rootfs
	mountpoint -q rootfs/proc

	run -0 runc delete -f test_host_mntns
	run ! mountpoint -q rootfs/proc
	run ! mountpoint -q rootfs
}

@test "runc run [host mount ns] unmounts container mounts on failure" {
	update_config '.hooks |= . + {"createRuntime": [{"path": "/bin/false"}]}'

	run ! runc run test_host_mntns
	run ! mountpoint -q rootfs/proc
	run ! mountpoint -q rootfs
}

@test "runc run [host mount ns] unmounts container mounts on mount failure" {
	# Make the last mount fail, so the hooks are never reached.
	update_config '.process.args = ["true"] | .process.terminal = false'
	cp config.json config.orig.json

	# A failure in the parent (runc run), which is asked to open the source.
	update_config '.mounts += [{"source": "/nonexistent", "destination": "/mnt", "type": "bind", "options": ["bind"]}]'
	run ! runc run test_host_mntns
	[[ "$output" == *"/nonexistent"* ]]
	run ! mountpoint -q rootfs/proc
	run ! mountpoint -q rootfs

	# A failure in the child (runc init).
	cp config.orig.json config.json
	update_config '.mounts += [{"source": "tmpfs", "destination": "/mnt", "type": "tmpfs", "options": ["nosuchoption"]}]'
	run ! runc run test_host_mntns
	[[ "$output" == *"error mounting"*"/mnt"* ]]
	run ! mountpoint -q rootfs/proc
	run ! mountpoint -q rootfs
}

@test "runc delete [host mount ns] keeps rootfs mounted by user" {
	# The rootfs is a mount point before the container is created
	# (and, if the bundle resides on a shared mount, it is a peer
	# of that mount).
	mount --bind rootfs rootfs

	run -0 runc run -d --console-socket "$CONSOLE_SOCKET" test_host_mntns
	testcontainer test_host_mntns running
	mountpoint -q rootfs/proc

	run -0 runc delete -f test_host_mntns
	run ! mountpoint -q rootfs/proc
	# The user mount must be kept intact.
	mountpoint -q rootfs
}

@test "runc delete [host mount ns] keeps user mount which replaced rootfs" {
	# Before Linux 6.8, there are no unique mount IDs, so a mount which
	# got the same ID can not be told from the one created by runc.
	requires_kernel 6.8

	# Make the parent of runc rootfs mount private, so that the mounts below
	# are not propagated, with the copies taking the free mount IDs.
	mount --bind rootfs rootfs
	mount --make-private rootfs

	run -0 runc run -d --console-socket "$CONSOLE_SOCKET" test_host_mntns
	testcontainer test_host_mntns running

	local id
	id=$(findmnt -n -o ID --mountpoint "$PWD/rootfs" | tail -1)

	# Stop the container, as otherwise it keeps the mounts (and their IDs) busy.
	run -0 runc kill test_host_mntns KILL
	wait_for_container 10 1 test_host_mntns stopped

	# Only unmount the runc mount (with everything under it), but not the
	# one below it.
	umount --lazy "$PWD/rootfs"
	# Use up the free mount IDs until the old one is reused.
	local found=''
	for _ in $(seq 100); do
		mount -t tmpfs user-mount rootfs
		if [ "$(findmnt -n -o ID --mountpoint "$PWD/rootfs" | tail -1)" -eq "$id" ]; then
			found=1
			break
		fi
		sleep 0.02
	done
	[ -n "$found" ] || skip "can not get the same mount ID"

	local before
	before=$(findmnt -n -o ID --mountpoint "$PWD/rootfs")
	run -0 runc delete test_host_mntns
	[ "$(findmnt -n -o ID --mountpoint "$PWD/rootfs")" = "$before" ]
}
