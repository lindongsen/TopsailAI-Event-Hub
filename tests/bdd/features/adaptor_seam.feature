@operator
Feature: An operator configures channels of different kinds and observes delivery
  As an operator
  I create channels of different kinds (webhook, local_notify, script) through the API
  So that I can deliver events through external adaptor processes

  Scenario: A webhook channel delivers through the adaptor process
    Given a running event_hub service
    And a webhook channel that accepts deliveries
    And an action rule that matches type "risk.delete"
    When I submit an event of type "risk.delete"
    Then a delivery is recorded for that event
    And the delivery reaches the delivered state
    And the delivery reports one attempt

  Scenario: A local_notify channel delivers through the adaptor process
    Given a running event_hub service
    And a local_notify channel using the log notifier
    And an action rule that matches type "audit.note"
    When I submit an event of type "audit.note"
    Then a delivery is recorded for that event
    And the delivery reaches the delivered state
    And the delivery reports one attempt

  Scenario: A script channel delivers a label-matched event through a deployment script
    Given a running event_hub service
    And a script channel running a deployment-owned script
    And a label rule that assigns "risk=high" when type is "risk.delete"
    And an action rule that matches label "risk=high"
    When I submit an event of type "risk.delete"
    Then a delivery is recorded for that event
    And the delivery reaches the delivered state
    And the delivery reports one attempt

  Scenario: A script channel naming a path outside the script directory is rejected at creation
    Given a running event_hub service
    When I create a script channel naming the absolute path "/bin/sh"
    Then the API rejects the channel with a clear error

  Scenario: A channel of an unknown kind is rejected at creation
    Given a running event_hub service
    When I create a channel of kind "unknown_kind"
    Then the API rejects the channel with a clear error

  Scenario: A channel with invalid config is rejected at creation
    Given a running event_hub service
    When I create a webhook channel with an invalid URL
    Then the API rejects the channel with a clear error
