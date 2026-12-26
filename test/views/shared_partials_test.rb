require "test_helper"

class SharedPartialsTest < ActionView::TestCase
  # Controllers inherit the application prefix, so shared partials render one another by name.
  setup { view.lookup_context.prefixes << "application" }

  test "field links its label, hint, and inline error to the control" do
    library = Library.new
    library.errors.add(:name, :blank)

    render partial: "application/field", locals: { form: form_for(library), attribute: :name, hint: "As published on RubyGems" }

    assert_select "label.field__label[for=library_name]"
    assert_select "input#library_name[aria-invalid=true][aria-describedby='library_name_hint library_name_error']"
    assert_select "p#library_name_hint", "As published on RubyGems"
    assert_select "p.field__error#library_name_error", library.errors.full_messages_for(:name).to_sentence
  end

  test "field leaves a valid control unmarked" do
    render partial: "application/field", locals: { form: form_for(Library.new), attribute: :manifest_path }

    assert_select "input#library_manifest_path:not([aria-invalid]):not([aria-describedby])"
    assert_select ".field__error", count: 0
  end

  test "field renders a checkbox after its label target" do
    render partial: "application/field", locals: { form: form_for(Library.new), attribute: :name, as: :check_box }

    assert_select ".field--checkbox input[type=checkbox]#library_name + label[for=library_name]"
  end

  test "flash announces notices politely and alerts assertively" do
    flash[:notice] = "Saved"
    flash[:alert] = "Failed"

    render partial: "application/flash"

    assert_select "#flash p.flash--notice[role=status]", "Saved"
    assert_select "#flash p.flash--alert[role=alert]", "Failed"
  end

  test "form errors summarize only base errors" do
    library = Library.new
    library.errors.add(:base, "Choose a repository you administer.")
    library.errors.add(:name, :blank)

    render partial: "application/form_errors", locals: { record: library }

    assert_select ".form__errors[role=alert] p", count: 1, text: "Choose a repository you administer."
  end

  test "copy field labels its read-only value and announces copying" do
    render partial: "application/copy_field", locals: { value: "https://example.com/enrollments/1", label: "Share link", id: "share" }

    assert_select "label[for=share]", "Share link"
    assert_select "input#share[readonly][value='https://example.com/enrollments/1'][data-clipboard-target=source]"
    assert_select "[data-controller=clipboard][data-clipboard-copied-label-value=?]", I18n.t("shared.copied")
    assert_select "[aria-live=polite][data-clipboard-target=status]"
  end

  test "page header renders only the parts it is given" do
    render partial: "application/page_header", locals: { title: "Packages" }

    assert_select "h1.page-header__title", "Packages"
    assert_select ".page-header__back, .eyebrow, .page-header__status, .page-header__description, .page-header__actions", count: 0
  end

  test "page header links back and shows its eyebrow, status, description and actions" do
    render partial: "application/page_header", locals: { title: "billing", eyebrow: "acme/pricing", description: "Coverage",
      back: [ "Packages", "/packages" ], status: tag.span("Enabled", class: "badge"), actions: tag.a("Invite", href: "/invite") }

    assert_select "a.page-header__back[href='/packages']", "Packages"
    assert_select ".eyebrow", "acme/pricing"
    assert_select ".page-header__status .badge", "Enabled"
    assert_select ".page-header__description", "Coverage"
    assert_select ".page-header__actions a[href='/invite']", "Invite"
  end

  test "overflow menu wires an accessible trigger to its hidden panel" do
    render partial: "application/overflow_menu", locals: { id: "more-menu", items: tag.a("Manage", href: "/manage", class: "overflow-menu__item") }

    assert_select ".overflow-menu[data-controller=menu]" do
      assert_select "button[aria-expanded=false][aria-controls=more-menu][aria-label=?]", I18n.t("shared.more_actions")
      assert_select "#more-menu.overflow-menu__panel[hidden] a.overflow-menu__item[href='/manage']", "Manage"
    end
  end

  test "code block offers a labelled copy button" do
    render partial: "application/code_block", locals: { code: "commitkin check" }

    assert_select "[data-controller=clipboard] code[data-clipboard-target=source]", "commitkin check"
    assert_select "button[data-action='clipboard#copy'][aria-label=?]", I18n.t("shared.copy")
  end

  test "check legend explains every published conclusion" do
    render partial: "application/check_legend", locals: { list_class: "summary-list" }

    assert_select "dl.summary-list > div", count: 4
    assert_select "dt .badge--fail", I18n.t("checks.conclusions.failure")
    assert_select "dd", I18n.t("checks.outcomes.cancelled")
  end

  test "execution outcome shows the reason, runner detail and workflow logs" do
    execution = build(:execution, reason: "build_failed", evidence: { "detail" => "gemspec not found" }, workflow_run_id: 42)
    repository = build(:repository)

    render partial: "application/execution_outcome", locals: { execution:, repository: }

    assert_select "p", I18n.t("reasons.build_failed")
    assert_select ".code-block", /gemspec not found/
    assert_select "a[href=?]", "https://github.com/#{repository.full_name}/actions/runs/42", I18n.t("application.execution_outcome.logs")
  end

  test "execution outcome is empty while nothing has been reported" do
    render partial: "application/execution_outcome", locals: { execution: build(:execution), repository: build(:repository) }

    assert_select "p", count: 0
  end

  private

  def form_for(record)
    ActionView::Helpers::FormBuilder.new(record.model_name.param_key, record, view, {})
  end
end
