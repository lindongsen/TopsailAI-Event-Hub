@operator
Feature: An operator sends mail through the deployment's mailbox account
  As an operator
  I create an email channel that names only recipients, a subject, and a body
  So that a matched event reaches the mailbox the deployment configured

  Scenario: An email channel delivers a matched event through the mailbox account
    Given a running event_hub service with a mailbox account configured
    And an email channel naming a recipient and a subject
    And an action rule that matches type "risk.delete"
    When I submit an event of type "risk.delete"
    Then the message arrives at the mailbox
    And the delivery reaches the delivered state with a successful result

  Scenario: An email channel naming the mailbox account is rejected at creation
    Given a running event_hub service with a mailbox account configured
    When I create an email channel whose config names an SMTP host
    Then the API rejects the channel with a clear error
