#!/usr/bin/env bash
# Boots a cloud image as the machine that the tests in this directory change,
# and prints the settings they need. It's meant for a throwaway Ubuntu machine
# with KVM, such as a GitHub Actions runner: it installs QEMU, edits /etc/hosts
# and stops the SSH server.
#
#   ./start-vm.sh <image URL> <directory for its files>
set -euo pipefail

image_url=$1
mkdir -p "$2"
dir=$(cd "$2" && pwd)
name=cinc-test.internal
# An address of its own, so that the VM's ports don't clash with this machine's.
# GitHub's runners use 127.0.0.2 themselves.
address=127.0.0.77

start_vm() {
  sudo qemu-system-x86_64 -enable-kvm -cpu host -smp 2 -m 4096 -display none -daemonize \
    -serial "file:$dir/console.log" \
    -drive "file=$dir/disk.qcow2,if=virtio" -drive "file=$dir/seed.iso,if=virtio,format=raw" \
    -netdev "user,id=net,hostfwd=tcp:$address:22-:22,hostfwd=tcp:$address:443-:443,hostfwd=tcp:$address:8443-:8443" \
    -device virtio-net-pci,netdev=net
}

{
  sudo apt-get update -q
  sudo apt-get install -qy --no-install-recommends qemu-system-x86 qemu-utils cloud-image-utils
  curl -fsSL --retry 5 --retry-all-errors "$image_url" -o "$dir/disk.qcow2"
  # Rocky 8's disk is already this big, and a disk can't shrink.
  qemu-img resize "$dir/disk.qcow2" 20G || true

  ssh-keygen -q -t ed25519 -N '' -f "$dir/key"
  cat >"$dir/user-data" <<EOF
#cloud-config
hostname: cinc-test
fqdn: $name
manage_etc_hosts: true
users:
  - name: ops
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys: ["$(cat "$dir/key.pub")"]
runcmd:
  # Rocky 8's image is too old to know the CA of packages.cinc.sh.
  - if command -v dnf; then dnf upgrade -y ca-certificates; fi
  # Turn on the firewall that comes with the system, where there is one.
  - if command -v dnf; then dnf install -y firewalld && systemctl enable --now firewalld; fi
  - if command -v ufw; then ufw allow 22/tcp && ufw --force enable; fi
EOF
  echo "instance-id: cinc-test" >"$dir/meta-data"
  cloud-localds "$dir/seed.iso" "$dir/user-data" "$dir/meta-data"

  sudo systemctl stop ssh.socket ssh.service || true
  echo "$address $name" | sudo tee -a /etc/hosts
  # Ports below 1024 take root.
  if ! start_vm; then
    sudo ss -ltnp
    exit 1
  fi

  for _ in $(seq 60); do
    ssh-keyscan -T 5 "$name" >"$dir/known_hosts" 2>/dev/null || true
    if [ -s "$dir/known_hosts" ] &&
      ssh -i "$dir/key" -o UserKnownHostsFile="$dir/known_hosts" -o BatchMode=yes "ops@$name" true; then
      ready=1
      break
    fi
    sleep 5
  done
  if [ -z "${ready:-}" ]; then
    sudo tail -50 "$dir/console.log"
    exit 1
  fi
  # Exits 2 for a warning, which is no reason to stop.
  ssh -i "$dir/key" -o UserKnownHostsFile="$dir/known_hosts" "ops@$name" 'cloud-init status --wait --long || [ $? = 2 ]'
} >&2

echo "CINC_TEST_SSH_HOST=$name"
echo "CINC_TEST_SSH_USER=ops"
echo "CINC_TEST_SSH_KEY=$dir/key"
echo "CINC_TEST_SSH_KNOWN_HOSTS=$dir/known_hosts"
