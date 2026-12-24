# Event Hub Web Dashboard

This folder is the independent static Web workspace for Event Hub. It has no build dependencies and no database client. The page is served at `/ui/` by the Event Hub binary and reads data only through documented `/v1` HTTP API endpoints.

The dashboard is read-only. It displays signal rules, label rules, policies (action rules), events with tags, and policy trigger status (deliveries). Event and delivery filters are passed to their APIs; rule and policy text filters are applied to API responses in the browser. All panels refresh every five seconds.
