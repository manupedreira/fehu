# agent

The manager agent process, in Python. It arrives in phase F3.

Contract with the Go service:

- Go launches the agent for each review, with a timeout and a token budget.
- The agent has no access to the database or the ledger.
- It queries data through read-only tools served by Go.
- Its only action is to propose orders, which the rules engine validates and executes.
- The contract is defined with JSON Schema in the repository and tested from both sides.
