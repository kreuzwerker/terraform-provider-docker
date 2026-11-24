# A three-tier stack: a web server which proxies to an application, which talks to a database.
# The tiers are separated by two networks, the web server is the only container with a published
# port and the database is only reachable from the application.

variable "build_context" {
  type        = string
  description = "The directory of the build context of the application image"
}

variable "app_version" {
  type        = string
  default     = "v1"
  description = "The tag of the application image, which is also built into the image"
}

variable "app_env" {
  type        = string
  default     = "staging"
  description = "The environment the application is told to run in"
}

variable "web_image" {
  type        = string
  default     = "nginx:1.19.1"
  description = "The image of the web server"
}

variable "web_release" {
  type        = string
  default     = "1"
  description = "The value of the release label of the web server"
}

variable "web_memory" {
  type        = number
  default     = 128
  description = "The memory limit of the web server in MB"
}

resource "docker_network" "frontend" {
  name = "tftest-stack-frontend"

  ipam_config {
    subnet  = "10.95.1.0/24"
    gateway = "10.95.1.1"
  }

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }
}

resource "docker_network" "backend" {
  name     = "tftest-stack-backend"
  internal = true

  ipam_config {
    subnet   = "10.95.2.0/24"
    gateway  = "10.95.2.1"
    ip_range = "10.95.2.128/25"
  }

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }
}

resource "docker_volume" "db_data" {
  name = "tftest-stack-db-data"

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }
}

resource "docker_volume" "assets" {
  name = "tftest-stack-assets"
}

resource "docker_image" "web" {
  name         = var.web_image
  keep_locally = true
}

resource "docker_image" "db" {
  name         = "redis:7-alpine"
  keep_locally = true
}

resource "docker_image" "app" {
  name = "tftest-stack-app:${var.app_version}"

  build {
    context = var.build_context
    build_args = {
      APP_VERSION = var.app_version
    }
  }
}

resource "docker_container" "db" {
  name    = "tftest-stack-db"
  image   = docker_image.db.image_id
  command = ["redis-server", "--appendonly", "yes"]
  restart = "unless-stopped"

  memory      = 128
  memory_swap = 256
  cpu_shares  = 512

  env = ["STACK_TIER=db"]

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }

  labels {
    label = "com.example.tier"
    value = "db"
  }

  networks_advanced {
    name         = docker_network.backend.name
    aliases      = ["db", "redis"]
    ipv4_address = "10.95.2.10"
  }

  volumes {
    volume_name    = docker_volume.db_data.name
    container_path = "/data"
  }

  tmpfs = {
    "/run/redis" = "rw,noexec,nosuid"
  }

  capabilities {
    drop = ["NET_RAW", "MKNOD"]
  }

  ulimit {
    name = "nofile"
    soft = 4096
    hard = 8192
  }

  healthcheck {
    test         = ["CMD", "redis-cli", "ping"]
    interval     = "5s"
    timeout      = "3s"
    start_period = "2s"
    retries      = 5
  }
}

resource "docker_container" "app" {
  name       = "tftest-stack-app"
  image      = docker_image.app.image_id
  hostname   = "app"
  entrypoint = ["/usr/local/bin/entrypoint.sh"]
  command    = ["httpd", "-f", "-p", "8080", "-h", "/www"]

  restart         = "on-failure"
  max_retry_count = 3

  memory      = 64
  memory_swap = 128

  env = [
    "APP_ENV=${var.app_env}",
    "DB_HOST=db",
    "DB_PORT=6379",
  ]

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }

  labels {
    label = "com.example.tier"
    value = "app"
  }

  networks_advanced {
    name         = docker_network.frontend.name
    aliases      = ["app", "api"]
    ipv4_address = "10.95.1.20"
  }

  networks_advanced {
    name         = docker_network.backend.name
    aliases      = ["app"]
    ipv4_address = "10.95.2.20"
  }

  ports {
    internal = 8080
  }

  mounts {
    type   = "volume"
    source = docker_volume.assets.name
    target = "/www/assets"
  }

  mounts {
    type   = "tmpfs"
    target = "/scratch"

    tmpfs_options {
      size_bytes = 1048576
    }
  }

  upload {
    file    = "/www/config.json"
    content = jsonencode({ stack = "tftest-stack", database = "db:6379" })
  }

  upload {
    file       = "/usr/local/bin/entrypoint.sh"
    executable = true
    content    = <<-EOT
      #!/bin/sh
      # publishes the environment of the application on the volume it shares with the web server
      echo "$APP_ENV" > /www/assets/env
      exec "$@"
    EOT
  }

  capabilities {
    add  = ["NET_ADMIN"]
    drop = ["MKNOD"]
  }

  ulimit {
    name = "nofile"
    soft = 2048
    hard = 4096
  }

  healthcheck {
    test         = ["CMD-SHELL", "wget -q -O /dev/null http://127.0.0.1:8080/version || exit 1"]
    interval     = "5s"
    timeout      = "3s"
    start_period = "2s"
    retries      = 5
  }

  depends_on = [docker_container.db]
}

resource "docker_container" "web" {
  name    = "tftest-stack-web"
  image   = docker_image.web.image_id
  restart = "always"

  memory      = var.web_memory
  memory_swap = var.web_memory * 2

  env = ["NGINX_ENTRYPOINT_QUIET_LOGS=1"]

  labels {
    label = "com.example.stack"
    value = "tftest-stack"
  }

  labels {
    label = "com.example.release"
    value = var.web_release
  }

  networks_advanced {
    name    = docker_network.frontend.name
    aliases = ["web", "www"]
  }

  ports {
    internal = 80
    external = 18580
    ip       = "127.0.0.1"
  }

  volumes {
    volume_name    = docker_volume.assets.name
    container_path = "/usr/share/nginx/html/assets"
    read_only      = true
  }

  upload {
    file    = "/etc/nginx/conf.d/default.conf"
    content = <<-EOT
      server {
        listen 80;

        location /assets/ {
          root /usr/share/nginx/html;
        }

        location / {
          proxy_pass http://app:8080;
        }
      }
    EOT
  }

  healthcheck {
    test         = ["CMD-SHELL", "test -s /var/run/nginx.pid"]
    interval     = "5s"
    timeout      = "3s"
    start_period = "2s"
    retries      = 5
  }

  depends_on = [docker_container.app]
}
