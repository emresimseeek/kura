### Fixed

- Clarify MCP automation guidance and refusals: align `field:ID` and `field:NAME` wording between `list_automations` and validation errors, resolve custom field names in automation condition keys (`field.`, `field_from.`, `field_to.`, `field_empty.`) and refuse duplicate targets, include `link` kinds, common condition keys, and `revision?` in `how`, refuse `link` actions without `issue_id` as `invalid`, point missing-part and stale-revision refusals from `save_automation` to `list_automations`, and keep original capitalization in suggested status, custom-field, and person names.
