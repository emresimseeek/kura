### Security

- An import from Jira stops with a message when the project has more than 500 statuses, 200 issue types or 5,000 versions, instead of holding up everybody else who saves.

### Changed

- An import from a self-hosted Jira creates only the issue types that the project lists or its issues use, not every type of the Jira instance.
