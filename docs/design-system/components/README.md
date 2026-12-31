# Tideline component catalog

Start with [interaction rules](../interactions.md). Each entry describes a shared control or pattern. The [Console](Console/README.md) owns Top Nav, grip, position buttons, chart interaction and workspace motion. Legacy props describe existing callers only.

- [ActionMenu](ActionMenu/README.md)
- [Button](Button/README.md)
- [Card](Card/README.md)
- [Console](Console/README.md)
- [CountBadge](CountBadge/README.md)
- [DetailGrid](DetailGrid/README.md)
- [DetailRow](DetailRow/README.md)
- [Dialog](Dialog/README.md)
- [DisplayModeSwitch](DisplayModeSwitch/README.md)
- [FilterSelect](FilterSelect/README.md)
- [Flash](Flash/README.md)
- [FormStep](FormStep/README.md)
- [KanbanBoard](KanbanBoard/README.md)
- [MessageComposer](MessageComposer/README.md)
- [Notice](Notice/README.md)
- [PageShell](PageShell/README.md)
- [PhotoDropzone](PhotoDropzone/README.md)
- [PhotoUploadList](PhotoUploadList/README.md)
- [RecordCard](RecordCard/README.md)
- [ResidentBar](ResidentBar/README.md)
- [RestoreConflictDialog](RestoreConflictDialog/README.md)
- [SaveStatus](SaveStatus/README.md)
- [Segmented](Segmented/README.md)
- [SortableTable](SortableTable/README.md)
- [StateGlyph](StateGlyph/README.md)
- [StatusBadge](StatusBadge/README.md)
- [Tabs](Tabs/README.md)
- [TextField](TextField/README.md)
- [TownSheet](TownSheet/README.md)

[Retired AdminBar](AdminBar/README.md) remains for historical links.

## Shared implementations by pattern

These controls inherit the [interaction rules](../interactions.md). Use the linked source for props and current implementation details.

### Console and navigation

Use the Console brief for position and dismissal. Preserve role and town context, expose search results to keyboard users, and restore focus after closing a menu. OceanBar applies to resident pages.

[AdminMenu](../../../web/src/nav/AdminMenu.tsx) · [AdminNav](../../../web/src/nav/AdminNav.tsx) · [AdminSection](../../../web/src/nav/AdminSection.tsx) · [AppLayout](../../../web/src/nav/AppLayout.tsx) · [ChartNotes](../../../web/src/nav/ChartNotes.tsx) · [ChartPlacementBar](../../../web/src/nav/ChartPlacementBar.tsx) · [ConsoleGrip](../../../web/src/nav/ConsoleGrip.tsx) · [ConsoleInView](../../../web/src/nav/ConsoleInView.tsx) · [ConsolePositionButtons](../../../web/src/nav/ConsolePositionButtons.tsx) · [ConsoleTopPill](../../../web/src/nav/ConsoleTopPill.tsx) · [ImpersonationBar](../../../web/src/nav/ImpersonationBar.tsx) · [ListMapSwitch](../../../web/src/nav/ListMapSwitch.tsx) · [NotificationBell](../../../web/src/nav/NotificationBell.tsx) · [OceanBar](../../../web/src/nav/OceanBar.tsx) · [UniversalSearch](../../../web/src/nav/UniversalSearch.tsx) · [chartPick](../../../web/src/nav/chartPick.tsx) · [chartRecords](../../../web/src/nav/chartRecords.tsx) · [consoleState](../../../web/src/nav/consoleState.tsx) · [recordSearch](../../../web/src/nav/recordSearch.tsx)

### Records and lists

Expose a named destination and active sort. Preserve filters on return. Give buttons inside a row their own targets.

[IndexPage](../../../web/src/ui/IndexPage.tsx) · [RecordIcon](../../../web/src/ui/RecordIcon.tsx) · [RowLink](../../../web/src/ui/RowLink.tsx) · [SortableTableColumns](../../../web/src/ui/SortableTableColumns.tsx)

### Forms and validation

Show instructions before entry. Identify required fields, keep input after errors and offer recovery. Keep suggestions keyboard accessible.

[DocumentConfigEditor](../../../web/src/ui/DocumentConfigEditor.tsx) · [DocumentField](../../../web/src/ui/DocumentField.tsx) · [DynamicField](../../../web/src/ui/DynamicField.tsx) · [FormShell](../../../web/src/ui/FormShell.tsx) · [GLCodeSelect](../../../web/src/ui/GLCodeSelect.tsx) · [MentionText](../../../web/src/ui/MentionText.tsx) · [MentionTextarea](../../../web/src/ui/MentionTextarea.tsx) · [StaffTextarea](../../../web/src/ui/StaffTextarea.tsx) · [ErrorBoundary](../../../web/src/ui/ErrorBoundary.tsx)

### Images

Allow keyboard selection and dismissal. Name the image and restore focus to the originating thumbnail.

[PhotoPicker](../../../web/src/ui/PhotoPicker.tsx) · [PhotoViewer](../../../web/src/ui/PhotoViewer.tsx)

### Payments and permits

Show the selected method, amount and consequence before commitment. Separate pending, completed and failed outcomes. Provide a safe return path.

[BankOnboarding](../../../web/src/ui/BankOnboarding.tsx) · [CheckoutResult](../../../web/src/ui/CheckoutResult.tsx) · [InvoicePayment](../../../web/src/ui/InvoicePayment.tsx) · [PaymentMethodChooser](../../../web/src/ui/PaymentMethodChooser.tsx) · [PermitActions](../../../web/src/ui/PermitActions.tsx)

### Chart and tasks

Keep chart controls stable when results change. Support direct selection and keyboard operation. A static backdrop may support a task. The Console keeps a live chart.

[AddTownDialog](../../../web/src/tideline/AddTownDialog.tsx) · [ChartBackdrop](../../../web/src/tideline/ChartBackdrop.tsx) · [ChartControls](../../../web/src/tideline/ChartControls.tsx) · [ChartSearch](../../../web/src/tideline/ChartSearch.tsx) · [TaskShell](../../../web/src/tideline/TaskShell.tsx)

### Record layout

Keep facts first on narrow screens. Pair status with text, identify the parent destination and preserve drafts while changing views.

[BillingBox](../../../web/src/tideline/BillingBox.tsx) · [Breadcrumb](../../../web/src/tideline/Breadcrumb.tsx) · [DetailsLayout](../../../web/src/tideline/DetailsLayout.tsx) · [DocumentsBox](../../../web/src/tideline/DocumentsBox.tsx) · [FactsBox](../../../web/src/tideline/FactsBox.tsx) · [FieldsBox](../../../web/src/tideline/FieldsBox.tsx) · [PermitsBox](../../../web/src/tideline/PermitsBox.tsx) · [StateBanner](../../../web/src/tideline/StateBanner.tsx) · [VesselsBox](../../../web/src/tideline/VesselsBox.tsx)

### Identity

Use an approved logo or the keeper mark. Keep a readable name and omit repeated accessible labels.

[AuthorityLogo](../../../web/src/tideline/AuthorityLogo.tsx) · [PierKeeperMark](../../../web/src/tideline/PierKeeperMark.tsx)
