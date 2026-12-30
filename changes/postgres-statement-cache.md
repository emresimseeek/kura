### Changed

- Raise the PostgreSQL prepared-statement cache from 64 to 512 statements per connection to avoid evicting and re-preparing repeated queries.
