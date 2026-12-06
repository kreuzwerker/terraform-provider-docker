resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_container" "foo" {
  name    = "tftest-nodrift-runtime"
  image   = docker_image.foo.name
  command = ["sleep", "600"]

  hostname    = "tftest-host"
  domainname  = "example.org"
  user        = "1000:1000"
  working_dir = "/tmp"
  env         = ["FOO=bar", "BAZ=qux"]
  group_add   = ["100"]

  labels {
    label = "env"
    value = "test"
  }

  dns        = ["8.8.8.8"]
  dns_opts   = ["rotate"]
  dns_search = ["example.com"]

  host {
    host = "testhost"
    ip   = "10.0.1.0"
  }

  capabilities {
    add  = ["NET_ADMIN", "CAP_SYS_TIME"]
    drop = ["CAP_CHOWN", "MKNOD"]
  }

  security_opts = ["no-new-privileges:true", "apparmor=unconfined"]

  log_driver = "json-file"
  log_opts = {
    max-size = "10m"
  }

  stop_signal  = "SIGQUIT"
  stop_timeout = 7
  init         = true

  restart         = "on-failure"
  max_retry_count = 3

  shm_size           = 128
  memory             = 256
  memory_swap        = 512
  memory_reservation = 128
  cpu_shares         = 512
  cpus               = "0.5"
  ipc_mode           = "private"
  cgroupns_mode      = "private"
  %s

  ulimit {
    name = "nofile"
    soft = 2000
    hard = 4000
  }

  sysctls = {
    "net.ipv4.ip_unprivileged_port_start" = "80"
  }

  healthcheck {
    test         = ["CMD", "true"]
    interval     = "5s"
    timeout      = "2s"
    start_period = "1s"
    retries      = 3
  }
}

# an image which is referenced by its digest and an unlimited swap
resource "docker_container" "digest" {
  name    = "tftest-nodrift-digest"
  image   = docker_image.foo.repo_digest
  command = ["sleep", "600"]

  memory      = 256
  memory_swap = -1
  stop_signal = "9"
}
