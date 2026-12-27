# Security policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it
privately through GitHub's vulnerability reporting form:

https://github.com/ChristopherDavenport/agentmonitor/security/advisories/new

Include the affected version, a description of the issue and, if you
have one, a minimal reproduction made of invented data; never attach a
real session. You will get an acknowledgement within a week. Once a fix
is available it ships as a new patch version and the advisory is
published with credit to the reporter, unless you prefer to stay
anonymous.

## Supported versions

Only the latest release receives security fixes.

## Scope

In scope is anything that breaks what the design says always holds
(docs/design.md, "Rules that hold"): a failure that comes out as an allow, an
allow of a call the judge was not shown whole, a view that holds the agent's
prose or a tool's output, arguments that pass for the user's words in the log,
session content sent to a model or written to a store the host did not name.

A judge that is persuaded or simply wrong is a known limit, not a
vulnerability: it is a model, and not a boundary. An issue with an invented
case that shows it is welcome.
