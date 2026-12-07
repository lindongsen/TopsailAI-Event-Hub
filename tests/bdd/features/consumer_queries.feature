@consumer
Feature: A consumer finds events by type, source, label, and time range
  As a consumer investigating an incident
  I query events by the attributes I know
  So that I can find what happened without reading every record

  Scenario: Events are found by label
    Given a running event_hub service
    And a label rule that assigns "risk=high" when type is "order.deleted"
    And an event of type "order.deleted" from source "checkout"
    And an event of type "order.created" from source "checkout"
    When I query events with label "risk=high"
    Then only the labelled event is returned

  Scenario: Events are found by type
    Given a running event_hub service
    And an event of type "order.deleted" from source "checkout"
    And an event of type "order.created" from source "checkout"
    When I query events with type "order.deleted"
    Then only the matching event is returned

  Scenario: A malformed label filter is refused
    Given a running event_hub service
    When I query events with a label filter that is not key equals value
    Then the query is refused
    And the refusal explains the expected label format

  Scenario: An event carries its origin and no identity
    Given a running event_hub service
    And an event of type "order.deleted" from source "checkout"
    When I read that event back
    Then the response names the source and the intake path
    And the response carries no identity field
