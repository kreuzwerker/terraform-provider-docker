resource "docker_image" "foo" {
  name         = "busybox:1.35.0"
  keep_locally = true
}

resource "docker_container" "foo" {
  name    = "tf-test"
  image   = docker_image.foo.image_id
  command = ["sleep", "600"]

  upload {
    content = "foo"
    file    = "/terraform/test.txt"
    owner   = "1000"
    group   = "1001"
  }
}
