resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_volume" "one" {
  name = "tftest-nodrift-volume-1"
}

resource "docker_volume" "two" {
  name = "tftest-nodrift-volume-2"
}

resource "docker_container" "foo" {
  name    = "tftest-nodrift-mounts"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  mounts {
    type      = "volume"
    source    = docker_volume.one.name
    target    = "/mnt/volume"
    read_only = true

    volume_options {
      no_copy = true
    }
  }

  mounts {
    type   = "bind"
    source = "/tmp"
    target = "/mnt/bind"

    bind_options {
      propagation = "rslave"
    }
  }

  mounts {
    type   = "tmpfs"
    target = "/mnt/tmpfs"

    tmpfs_options {
      size_bytes = 1048576
    }
  }

  volumes {
    volume_name    = docker_volume.two.name
    container_path = "/vol/named"
  }

  volumes {
    host_path      = "/tmp"
    container_path = "/vol/host"
    read_only      = true
  }

  volumes {
    container_path = "/vol/anonymous"
  }

  tmpfs = {
    "/tmpfs/options"  = "rw,noexec,nosuid"
    "/tmpfs/defaults" = ""
  }
}
