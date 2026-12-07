@operator
Feature: An operator configures rules and observes whether a behaviour arrived
  As an operator
  I define signal rules, label rules, and action rules through the API
  So that I can tell whether the pipeline works and why a behaviour did or did not arrive

  Scenario: A matching action rule delivers a notification
    Given a running event_hub service
    And a webhook channel that accepts deliveries
    And an action rule that matches type "risk.opened"
    When I submit an event of type "risk.opened"
    Then a delivery is recorded for that event
    And the delivery reports the action rule that selected it
    And the delivery reaches the delivered state

  Scenario: An event that matches no action rule produces no delivery
    Given a running event_hub service
    And an action rule that matches type "risk.opened"
    When I submit an event of type "unrelated.event"
    Then no delivery is recorded for that event

  Scenario: A disabled action rule does not deliver
    Given a running event_hub service
    And a webhook channel that accepts deliveries
    And a disabled action rule that matches type "risk.opened"
    When I submit an event of type "risk.opened"
    Then no delivery is recorded for that event

  Scenario: A label rule attaches a label that an action rule can match
    Given a running event_hub service
    And a webhook channel that accepts deliveries
    And a label rule that assigns "risk=high" when type is "order.deleted"
    And an action rule that matches label "risk=high"
    When I submit an event of type "order.deleted"
    Then the stored event carries the label "risk=high"
    And a delivery is recorded for that event

  Scenario: A signal rule promotes a matching signal into an event
    Given a running event_hub service
    And a signal rule that matches type "db.pool.exhausted"
    When I submit a signal of type "db.pool.exhausted"
    Then an event is stored with intake path "signal"
    And the stored event names the signal rule that promoted it

  Scenario: A signal that matches no signal rule is not promoted
    Given a running event_hub service
    And a signal rule that matches type "db.pool.exhausted"
    When I submit a signal of type "unrelated.signal"
    Then no event is stored for that signal
