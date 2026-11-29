require "test_helper"

class SharedPartialsTest < ActionView::TestCase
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
    render partial: "application/field", locals: { form: form_for(Library.new), attribute: :gemspec_path }

    assert_select "input#library_gemspec_path:not([aria-invalid]):not([aria-describedby])"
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

  private

  def form_for(record)
    ActionView::Helpers::FormBuilder.new(record.model_name.param_key, record, view, {})
  end
end
