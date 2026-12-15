# Notification destinations, channels and workflows.
#   EMAIL   -> var.alert_email
#   WEBHOOK -> https://example.com/hook (reserved example domain, not a real receiver; a fired alert POSTs here and gets an error)

resource "newrelic_notification_destination" "email" {
  account_id = var.account_id
  name       = "${local.name_prefix}Email - QA"
  type       = "EMAIL"

  property {
    key   = "email"
    value = var.alert_email
  }
}

resource "newrelic_notification_destination" "webhook" {
  account_id = var.account_id
  name       = "${local.name_prefix}Webhook - dummy"
  type       = "WEBHOOK"

  property {
    key   = "url"
    value = "https://example.com/hook"
  }
}

resource "newrelic_notification_channel" "email" {
  account_id     = var.account_id
  name           = "${local.name_prefix}Email channel"
  type           = "EMAIL"
  destination_id = newrelic_notification_destination.email.id
  product        = "IINT"

  property {
    key   = "subject"
    value = "[migrate-test] {{ issueTitle }}"
  }
}

resource "newrelic_notification_channel" "webhook" {
  account_id     = var.account_id
  name           = "${local.name_prefix}Webhook channel"
  type           = "WEBHOOK"
  destination_id = newrelic_notification_destination.webhook.id
  product        = "IINT"

  property {
    key   = "payload"
    label = "Payload Template"
    value = jsonencode({
      id       = "{{ issueId }}"
      title    = "{{ annotations.title.[0] }}"
      priority = "{{ priority }}"
      state    = "{{ state }}"
      url      = "{{ issuePageUrl }}"
    })
  }
}

# One workflow per policy: issues from that policy go to both channels.
locals {
  workflow_policies = {
    apm_performance = newrelic_alert_policy.apm_performance
    apm_errors      = newrelic_alert_policy.apm_errors
    infrastructure  = newrelic_alert_policy.infrastructure
    logs_browser    = newrelic_alert_policy.logs_browser
  }
}

resource "newrelic_workflow" "policy" {
  for_each = local.workflow_policies

  account_id            = var.account_id
  name                  = "${local.name_prefix}Route ${each.value.name}"
  muting_rules_handling = "NOTIFY_ALL_ISSUES"
  enabled               = true

  issues_filter {
    name = "policy-${each.key}"
    type = "FILTER"

    predicate {
      attribute = "labels.policyIds"
      operator  = "EXACTLY_MATCHES"
      values    = [each.value.id]
    }
  }

  destination {
    channel_id = newrelic_notification_channel.email.id
  }

  destination {
    channel_id = newrelic_notification_channel.webhook.id
  }
}
