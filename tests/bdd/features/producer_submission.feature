@producer
Feature: A producer submits an event and receives a stable identifier
  As a producer
  I submit an event with one HTTP POST
  So that I can correlate my operation with the stored record

  Scenario: A well-formed event is accepted and returns an identifier
    Given a running event_hub service
    When I submit an event of type "order.deleted" from source "checkout"
    Then the submission succeeds
    And the response carries an event identifier
    And the event can be read back by that identifier

  Scenario: A repeated submission of the same event is not stored twice
    Given a running event_hub service
    When I submit the same event twice
    Then the first submission reports the event was created
    And the second submission reports the event already existed
    And both submissions return the same event identifier

  Scenario Outline: An event missing a required attribute is refused
    Given a running event_hub service
    When I submit an event without "<attribute>"
    Then the submission is refused
    And the refusal names the missing attribute "<attribute>"

    Examples:
      | attribute   |
      | specversion |
      | id          |
      | source      |
      | type        |
