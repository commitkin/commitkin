require "test_helper"

class LibraryTest < ActiveSupport::TestCase
  setup { @library = create(:library, repository: repositories(:one)) }

  test "a fork pull request runs only on enrolled apps that allow forks" do
    internal = create(:consumer, :enabled, library: @library)
    create(:consumer, library: @library)
    enrollment = create(:enrollment, producer: @library.repository, allow_forks: true)
    enrolled = create(:consumer, :enabled, library: @library, repository: enrollment.app, enrollment:)

    assert_equal [ internal, enrolled ].sort_by(&:id), @library.eligible_consumers(fork: false).sort_by(&:id)
    assert_equal [ enrolled ], @library.eligible_consumers(fork: true)
  end

  test "coverage counts verified and discovered consumers per gem" do
    create(:consumer, :enabled, library: @library)
    create(:consumer, library: @library)
    uncovered = create(:library)

    assert_equal({ @library.id => { verified: 1, found: 2 } }, Library.coverage([ @library, uncovered ]))
  end

  test "the setup checklist follows installation, discovery and verification" do
    assert_equal({ install: false, discover: false, verify: false }, @library.setup_checklist)

    app = create(:repository, github_installation: @library.repository.github_installation)
    assert_equal({ install: true, discover: false, verify: false }, @library.setup_checklist)

    consumer = create(:consumer, library: @library, repository: app)
    assert_equal({ install: true, discover: true, verify: false }, @library.setup_checklist)

    consumer.update!(state: "enabled", configuration_key: SecureRandom.uuid, command: "bin/rails test")
    assert_equal({ install: true, discover: true, verify: true }, @library.setup_checklist)
  end
end
