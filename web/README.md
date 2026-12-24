# Event Hub Web Dashboard

This folder is the independent static Web workspace for Event Hub. It has no build dependencies and no database client. The page is served at `/ui/` by the Event Hub binary and reads data only through documented `/v1` HTTP API endpoints.

The dashboard is read-only. It displays signal rules, label rules, policies (action rules), events with tags, and policy trigger status (deliveries). Event and delivery filters are passed to their APIs; rule and policy text filters are applied to API responses in the browser. All panels refresh every five seconds.

The caller identity the operator types is kept in the browser (`localStorage`, key `event-hub-identity`) and reused on the next load, so it does not have to be typed again after a reload. The page ships no default identity, requests no data while the field is empty, and shows a notice asking for an identity. The value is sent only as the `x-external-user-id` request header; the server never stores it.
