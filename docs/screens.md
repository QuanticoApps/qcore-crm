# The screens

They work like a spreadsheet: one tab per object along the top, click a cell to edit it.

- **Account**, then **New object**, makes a custom object. It gets its own tab. The objects you made are listed there under **Your objects**. **Delete** beside one erases it for good: its tab, its rows, and the links other tabs hold to it. You type the object's name to confirm. Use **Export all data** first if you want a copy.
- Click a column heading to sort the whole list by that field, across every page. Click it again to reverse it, and a third time to go back to newest first. An arrow in the heading shows which column and which way. Text sorts whatever its capitals, numbers and dates in order, linked rows by the name shown, and rows with no value come last. The sort stays with search, filters, paging and Refresh, and the browser remembers it for each tab.
- **Filter** shows only the rows where a field has a value, for example *Industry is Legal*. Each filter in use shows next to the button; click it to remove it.
- **Columns** chooses which of the tab's fields show as columns: show another one, hide any one, drag one to another place, or delete a field you added. A hidden field that must be filled in shows again while you add a row. It also adds a related list as a column: on Accounts, **Contacts** shows from the start, and its link in each row opens the Contacts tab filtered to that account's contacts.
- **Fields** lists that tab's fields. Make a new field, change a name, make one required, set choices or limits, or delete a field you added. Deleting a field erases its values on every row for good; hiding it under **Columns** keeps them.
- **Rules** lists that tab's validation rules. A rule is checked on every save, for example *if Type is Customer, Phone must be filled in*.
- **Account** opens as a list of groups that fold open and shut: **Objects**, **Your sign-in**, **Keys and AI assistants**, **Your data**, **Updates** and **Help**. This browser remembers which ones you opened.
- **Account** shows the version number of the CRM at the very top. Tell it to whoever helps you. **Account** also changes your password, makes keys for programs, shows the address for AI assistants, and updates the CRM when a newer version is on GitHub.
- **Account**, then **Help**, then **Ask a question or request a feature**, writes to the makers of Quantico Core. The answer comes by email. The form says what is sent.
- **Account**, then **Your data**, then **Export all data**, downloads one JSON file with everything in the CRM: every object with its fields, rules and rows, and the emails filed on them. Passwords, keys and the Gmail connection are never in it. A program can fetch the same file with a key: `GET /v1/t/<your CRM>/export`.
