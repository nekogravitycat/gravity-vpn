terraform {
  required_providers {
    vultr = {
      source = "vultr/vultr"
    }
  }
}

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
}

resource "vultr_firewall_group" "vpn" {
  description = var.deployment.label
}

resource "vultr_firewall_rule" "ssh" {
  firewall_group_id = vultr_firewall_group.vpn.id
  protocol          = "tcp"
  ip_type           = "v4"
  subnet            = var.deployment.manager_ip
  subnet_size       = 32
  port              = "22"
}

resource "vultr_firewall_rule" "vpn" {
  firewall_group_id = vultr_firewall_group.vpn.id
  protocol          = "udp"
  ip_type           = "v4"
  subnet            = "0.0.0.0"
  subnet_size       = 0
  port              = tostring(var.deployment.port)
}

resource "vultr_instance" "vpn" {
  depends_on        = [vultr_firewall_rule.ssh, vultr_firewall_rule.vpn]
  region            = var.deployment.region
  plan              = var.deployment.plan
  os_id             = var.deployment.os_id
  label             = var.deployment.label
  tags              = [var.deployment.label]
  backups           = "disabled"
  enable_ipv6       = false
  firewall_group_id = vultr_firewall_group.vpn.id
  user_data         = var.user_data
}

output "guest" {
  value = {
    instance = vultr_instance.vpn.id
    firewall = vultr_firewall_group.vpn.id
    ip       = vultr_instance.vpn.main_ip
  }
}
