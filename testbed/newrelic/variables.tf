variable "account_id" {
  description = "New Relic account ID that will own the test resources."
  type        = number
}

variable "region" {
  description = "New Relic data center region: US or EU."
  type        = string
  default     = "US"

  validation {
    condition     = contains(["US", "EU"], var.region)
    error_message = "region must be either \"US\" or \"EU\"."
  }
}

variable "alert_email" {
  description = "Recipient of the EMAIL notification destination. Placeholder by default (.invalid never resolves)."
  type        = string
  default     = "qa@example.com"
}

variable "host_name" {
  description = "Host name (or fragment) used to scope infrastructure dashboards and host alert conditions. Matched with LIKE '%<value>%'."
  type        = string
  default     = "CRUSADER"
}

# NOTE: there is deliberately no api_key variable. The provider reads the
# NEW_RELIC_API_KEY environment variable, so the key never lands in a
# .tf, .tfvars or state-adjacent file you author.
