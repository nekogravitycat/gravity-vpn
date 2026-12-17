variable "deployment" {
  type = object({
    label      = string
    region     = string
    plan       = string
    os_id      = number
    manager_ip = string
    port       = number
  })
}

variable "user_data" {
  type      = string
  sensitive = true
  default   = ""
}
