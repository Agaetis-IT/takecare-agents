Fixed

- An agent no longer loses its tools for a turn when the late close of an earlier model connection falls on the connection to its tool servers: kagent 0.10.7's Python runtime left one model connection open per turn, and could then wait 30 seconds and answer without any tool. Every role's `ModelConfig` now asks for the connection to be closed after each answer (`defaultHeaders`, `Connection: close`), and the operator's admission policy allows that header and no other.
